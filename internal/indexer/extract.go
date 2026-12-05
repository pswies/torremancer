package indexer

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/tidwall/gjson"
	"golang.org/x/net/html/charset"

	"github.com/pswies/torremancer/internal/sanitize"
)

// row is one result row in a parsed response.
type row interface {
	// value returns the text at from, or the attribute attr of the node at
	// from; ok is false when nothing is there.
	value(from, attr string) (v string, ok bool)
	// values returns every value at from: each element of an array, or
	// each matching node.
	values(from, attr string) []string
}

// document is a parsed response.
type document interface {
	rows(spec *ResultsSpec) ([]row, error)
	// root is the whole document as one row, for detail pages.
	root() row
}

func parseDocument(kind Kind, body []byte, contentType string) (document, error) {
	switch kind {
	case KindJSON:
		body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
		if !gjson.ValidBytes(body) {
			return nil, errors.New("response is not valid JSON")
		}
		return jsonDocument{gjson.ParseBytes(body)}, nil
	case KindHTML:
		r, err := charset.NewReader(bytes.NewReader(body), contentType)
		if err != nil {
			return nil, fmt.Errorf("decoding page: %w", err)
		}
		doc, err := goquery.NewDocumentFromReader(r)
		if err != nil {
			return nil, fmt.Errorf("parsing HTML: %w", err)
		}
		return htmlDocument{doc}, nil
	case KindRSS:
		n, err := parseXML(body)
		if err != nil {
			return nil, err
		}
		return xmlDocument{n}, nil
	}
	return nil, fmt.Errorf("unknown kind %q", kind)
}

// JSON

type jsonDocument struct{ r gjson.Result }

type jsonRow struct {
	r      gjson.Result
	parent *gjson.Result
}

func (d jsonDocument) root() row { return jsonRow{r: d.r} }

func (d jsonDocument) rows(spec *ResultsSpec) ([]row, error) {
	var out []row
	for _, r := range elements(d.r.Get(spec.Rows)) {
		if spec.Expand == "" {
			out = append(out, jsonRow{r: r})
			continue
		}
		parent := r
		for _, child := range elements(r.Get(spec.Expand)) {
			out = append(out, jsonRow{r: child, parent: &parent})
		}
	}
	return out, nil
}

// elements returns the items of an array, or a single non-array value as a
// one-item list.
func elements(r gjson.Result) []gjson.Result {
	switch {
	case !r.Exists() || r.Type == gjson.Null:
		return nil
	case r.IsArray():
		return r.Array()
	}
	return []gjson.Result{r}
}

func (j jsonRow) value(from, _ string) (string, bool) {
	r := j.r
	if rest, ok := strings.CutPrefix(from, "parent."); ok && j.parent != nil {
		r, from = *j.parent, rest
	}
	if from != "" && from != "@this" {
		r = r.Get(from)
	}
	if !r.Exists() || r.Type == gjson.Null {
		return "", false
	}
	if r.Type == gjson.Number {
		return r.Raw, true
	}
	return r.String(), true
}

func (j jsonRow) values(from, _ string) []string {
	r := j.r
	if rest, ok := strings.CutPrefix(from, "parent."); ok && j.parent != nil {
		r, from = *j.parent, rest
	}
	if from != "" && from != "@this" {
		r = r.Get(from)
	}
	var out []string
	var walk func(r gjson.Result)
	walk = func(r gjson.Result) {
		switch {
		case !r.Exists() || r.Type == gjson.Null:
		case r.IsArray():
			for _, e := range r.Array() {
				walk(e)
			}
		case r.Type == gjson.Number:
			out = append(out, r.Raw)
		default:
			out = append(out, r.String())
		}
	}
	walk(r)
	return out
}

// HTML

type htmlDocument struct{ doc *goquery.Document }

type htmlRow struct{ s *goquery.Selection }

func (d htmlDocument) root() row { return htmlRow{d.doc.Selection} }

func (d htmlDocument) rows(spec *ResultsSpec) (out []row, err error) {
	defer func() {
		// cascadia panics on some selectors that compile but cannot match.
		if p := recover(); p != nil {
			out, err = nil, fmt.Errorf("selector %q: %v", spec.Rows, p)
		}
	}()
	d.doc.Find(spec.Rows).Each(func(_ int, s *goquery.Selection) {
		out = append(out, htmlRow{s})
	})
	return out, nil
}

func (h htmlRow) value(from, attr string) (string, bool) {
	s := h.s
	if from != "" {
		s = s.Find(from).First()
	}
	if s.Length() == 0 {
		return "", false
	}
	if attr != "" {
		return s.Attr(attr)
	}
	return strings.Join(strings.Fields(s.Text()), " "), true
}

func (h htmlRow) values(from, attr string) []string {
	s := h.s
	if from != "" {
		s = s.Find(from)
	}
	var out []string
	s.Each(func(_ int, e *goquery.Selection) {
		if v, ok := (htmlRow{e}).value("", attr); ok {
			out = append(out, v)
		}
	})
	return out
}

// XML

type xmlNode struct {
	name     string
	attrs    map[string]string
	children []*xmlNode
	text     strings.Builder
}

type xmlDocument struct{ n *xmlNode }

func (d xmlDocument) root() row { return d.n }

// rssRowName is the element that holds one result in a feed.
func rssRowName(spec *ResultsSpec) string {
	if spec.Rows == "" {
		return "item"
	}
	return spec.Rows
}

// hasElement reports whether body contains an opening tag <name>, <name
// ...> or <name/>.
func hasElement(body []byte, name string) bool {
	return hasTag(body, "<"+name)
}

// feedTags are the root and channel elements of RSS, Atom and RDF feeds,
// in lowercase.
var feedTags = []string{"rss", "channel", "feed", "rdf:rdf"}

// looksLikeFeed reports whether body has an opening or closing feed tag,
// ignoring case. An empty search may answer with only closing tags.
func looksLikeFeed(body []byte) bool {
	lower := bytes.ToLower(body)
	for _, name := range feedTags {
		if hasTag(lower, "<"+name) || hasTag(lower, "</"+name) {
			return true
		}
	}
	return false
}

// hasTag reports whether body contains prefix followed by whitespace, ">"
// or "/", so that "<item" does not match "<items>".
func hasTag(body []byte, prefix string) bool {
	open := []byte(prefix)
	for i := bytes.Index(body, open); i >= 0; {
		end := i + len(open)
		if end < len(body) && bytes.IndexByte([]byte(" \t\r\n>/"), body[end]) >= 0 {
			return true
		}
		next := bytes.Index(body[end:], open)
		if next < 0 {
			return false
		}
		i = end + next
	}
	return false
}

func (d xmlDocument) rows(spec *ResultsSpec) ([]row, error) {
	name := rssRowName(spec)
	var out []row
	var walk func(n *xmlNode)
	walk = func(n *xmlNode) {
		for _, c := range n.children {
			if c.name == name {
				out = append(out, c)
				continue
			}
			walk(c)
		}
	}
	walk(d.n)
	return out, nil
}

func (n *xmlNode) value(from, attr string) (string, bool) {
	target := n
	if from != "" {
		target = n.find(from)
	}
	if target == nil {
		return "", false
	}
	if attr != "" {
		v, ok := target.attrs[attr]
		return v, ok
	}
	var b strings.Builder
	target.collectText(&b)
	return strings.TrimSpace(b.String()), true
}

func (n *xmlNode) values(from, attr string) []string {
	targets := []*xmlNode{n}
	if from != "" {
		targets = n.findAll(from, nil)
	}
	var out []string
	for _, t := range targets {
		if v, ok := t.value("", attr); ok {
			out = append(out, v)
		}
	}
	return out
}

// findAll appends every descendant named name to out, depth first, not
// looking inside a match.
func (n *xmlNode) findAll(name string, out []*xmlNode) []*xmlNode {
	for _, c := range n.children {
		if c.name == name {
			out = append(out, c)
			continue
		}
		out = c.findAll(name, out)
	}
	return out
}

// find returns the first descendant named name, depth first.
func (n *xmlNode) find(name string) *xmlNode {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
		if f := c.find(name); f != nil {
			return f
		}
	}
	return nil
}

func (n *xmlNode) collectText(b *strings.Builder) {
	b.WriteString(n.text.String())
	for _, c := range n.children {
		c.collectText(b)
	}
}

// parseXML builds a tree whose element and attribute names carry the
// prefix declared in the document ("nyaa:infoHash"), so definitions can
// name them as they appear in the feed.
func parseXML(body []byte) (*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = charset.NewReaderLabel

	prefixes := map[string]string{}
	name := func(n xml.Name) string {
		if n.Space == "" {
			return n.Local
		}
		if p, ok := prefixes[n.Space]; ok {
			if p == "" {
				return n.Local
			}
			return p + ":" + n.Local
		}
		// An undeclared prefix is reported by the decoder as the space.
		return n.Space + ":" + n.Local
	}

	root := &xmlNode{}
	stack := []*xmlNode{root}
	sawElement := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if sawElement {
				break
			}
			return nil, fmt.Errorf("parsing XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			sawElement = true
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns":
					prefixes[a.Value] = a.Name.Local
				case a.Name.Space == "" && a.Name.Local == "xmlns":
					prefixes[a.Value] = ""
				}
			}
			n := &xmlNode{name: name(t.Name), attrs: map[string]string{}}
			for _, a := range t.Attr {
				n.attrs[name(a.Name)] = a.Value
			}
			top := stack[len(stack)-1]
			top.children = append(top.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			stack[len(stack)-1].text.Write(t)
		}
	}
	if !sawElement {
		return nil, errors.New("response is not XML")
	}
	return root, nil
}

// rowValues applies the field rules to one row. It returns the final string
// value of every field; result fields without a rule are absent.
func rowValues(r row, fields map[string]FieldRule) map[string]string {
	vals := make(map[string]string, len(fields))
	var templated []string
	for _, name := range sortedKeys(fields) {
		rule := fields[name]
		if rule.Template != "" {
			templated = append(templated, name)
			continue
		}
		raw := ""
		if rule.From != "" {
			raw, _ = r.value(rule.From, rule.Attr)
		}
		if rule.repair {
			raw = repairMojibake(raw)
		}
		vals[name] = rule.refine(sanitize.Text(raw))
	}
	for _, name := range templated {
		rule := fields[name]
		raw := substitute(rule.Template, vals, func(s string) string { return s })
		vals[name] = rule.refine(raw)
	}
	return vals
}

// rowValueLists is rowValues keeping every value a rule finds. A template
// uses the first value of each field it refers to.
func rowValueLists(r row, fields map[string]FieldRule) map[string][]string {
	lists := make(map[string][]string, len(fields))
	first := make(map[string]string, len(fields))
	var templated []string
	for _, name := range sortedKeys(fields) {
		rule := fields[name]
		if rule.Template != "" {
			templated = append(templated, name)
			continue
		}
		var raws []string
		if rule.From != "" {
			raws = r.values(rule.From, rule.Attr)
		}
		var vals []string
		for _, raw := range raws {
			if rule.repair {
				raw = repairMojibake(raw)
			}
			vals = appendDistinct(vals, rule.refine(sanitize.Text(raw)))
		}
		if len(vals) == 0 {
			vals = appendDistinct(vals, rule.refine(""))
		}
		lists[name] = vals
		if len(vals) > 0 {
			first[name] = vals[0]
		}
	}
	for _, name := range templated {
		rule := fields[name]
		raw := substitute(rule.Template, first, func(s string) string { return s })
		lists[name] = appendDistinct(nil, rule.refine(raw))
	}
	return lists
}

func appendDistinct(list []string, v string) []string {
	if v == "" || slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

// refine runs the regex, in, map and default steps.
func (f *FieldRule) refine(v string) string {
	if f.re != nil && v != "" {
		m := f.re.FindStringSubmatch(v)
		switch {
		case m == nil:
			v = ""
		case len(m) > 1:
			v = m[1]
		default:
			v = m[0]
		}
		v = strings.TrimSpace(v)
	}
	if f.In != nil {
		in := false
		for _, w := range f.In {
			in = in || strings.EqualFold(w, v)
		}
		v = strconv.FormatBool(in)
	}
	if f.Map != nil {
		v = lookupMap(f.Map, v)
	}
	if v == "" {
		v = f.Default
	}
	return v
}

// lookupMap finds v in m without regard to case. An exact key wins; a key
// ending in "*" matches by prefix, the longest prefix first. No match
// yields "".
func lookupMap(m map[string]string, v string) string {
	best, bestLen := "", -1
	for k, out := range m {
		if strings.EqualFold(k, v) {
			return out
		}
		if prefix, ok := strings.CutSuffix(k, "*"); ok && len(prefix) > bestLen &&
			len(v) >= len(prefix) && strings.EqualFold(v[:len(prefix)], prefix) {
			best, bestLen = out, len(prefix)
		}
	}
	return best
}

// makeResult converts field values to a Result. ok is false when the row
// lacks a title or any way to reach the torrent.
func makeResult(def *Definition, vals map[string]string, page *url.URL) (Result, bool) {
	r := Result{IndexerID: def.ID, Seeders: -1, Leechers: -1}
	fill(&r, def.Results.Fields, vals, page)
	finishLinks(&r)
	if r.Category == "" {
		r.Category = CategoryOther
		if len(def.Categories) == 1 {
			r.Category = def.Categories[0]
		}
	}
	reachable := r.InfoHash != "" || r.Magnet != "" || r.TorrentURL != "" ||
		(def.Detail != nil && r.DetailsURL != "")
	return r, r.Title != "" && reachable
}

// fill sets the fields of r that are still empty from vals.
func fill(r *Result, rules map[string]FieldRule, vals map[string]string, page *url.URL) {
	for name, v := range vals {
		if v == "" {
			continue
		}
		parse := rules[name].Parse
		switch name {
		case FieldTitle:
			setString(&r.Title, v)
		case FieldInfoHash:
			setString(&r.InfoHash, NormaliseInfoHash(v))
		case FieldMagnet:
			if len(v) > 8 && strings.EqualFold(v[:8], "magnet:?") {
				setString(&r.Magnet, v)
			}
		case FieldTorrentURL:
			setString(&r.TorrentURL, absoluteURL(page, v))
		case FieldDetailsURL:
			setString(&r.DetailsURL, absoluteURL(page, v))
		case FieldSize:
			if n, ok := parseSize(v, parse); ok && n > 0 && r.Size == 0 {
				r.Size = n
			}
		case FieldSeeders:
			if n, ok := parseInt(v); ok && n >= 0 && r.Seeders < 0 {
				r.Seeders = clampInt(n)
			}
		case FieldLeechers:
			if n, ok := parseInt(v); ok && n >= 0 && r.Leechers < 0 {
				r.Leechers = clampInt(n)
			}
		case FieldPublished:
			if t, ok := parseTime(v, parse); ok && r.Published.IsZero() {
				r.Published = t
			}
		case FieldCategory:
			if c := Category(strings.ToLower(v)); c.Valid() && r.Category == "" {
				r.Category = c
			}
		case FieldIMDbID:
			setString(&r.IMDbID, normaliseIMDbID(v))
		case FieldTrusted:
			r.Trusted = r.Trusted || parseBool(v)
		}
	}
}

func setString(dst *string, v string) {
	if *dst == "" {
		*dst = v
	}
}

// clampInt converts a count to int, limiting it to the range from zero to
// the largest int of the platform.
func clampInt(n int64) int {
	if n < 0 {
		return 0
	}
	if n > math.MaxInt {
		return math.MaxInt
	}
	return int(n)
}

// finishLinks derives the info-hash from the magnet link, or a magnet link
// from the info-hash, whichever is missing.
func finishLinks(r *Result) {
	if r.InfoHash == "" && r.Magnet != "" {
		r.InfoHash = InfoHashFromMagnet(r.Magnet)
	}
	if r.Magnet == "" && r.InfoHash != "" {
		r.Magnet = MagnetFromInfoHash(r.InfoHash, r.Title)
	}
}
