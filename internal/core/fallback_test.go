package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/torrent"
)

// scriptedAdder records each request and answers it with answer.
type scriptedAdder struct {
	calls  []torrent.AddRequest
	answer func(n int, req torrent.AddRequest) (torrent.ID, error)
}

func (a *scriptedAdder) Add(_ context.Context, req torrent.AddRequest) (torrent.ID, error) {
	a.calls = append(a.calls, req)
	return a.answer(len(a.calls), req)
}

// unreadable is an engine error for a .torrent file cut off by the site;
// like the engine's, it shows the address only redacted.
func unreadable(u string) error {
	return fmt.Errorf("%w: %s: unexpected EOF", torrent.ErrTorrentFile, httpx.RedactURL(u))
}

// failTorrentFiles fails every .torrent URL with torrent.ErrTorrentFile and
// adds every magnet as hashB.
func failTorrentFiles(_ int, req torrent.AddRequest) (torrent.ID, error) {
	if req.TorrentURL != "" {
		return "", unreadable(req.TorrentURL)
	}
	return hashB, nil
}

func bufferLog() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func TestAddReleaseFallsBackToInfoHash(t *testing.T) {
	eng := &scriptedAdder{answer: failTorrentFiles}
	log, buf := bufferLog()
	r := release.Release{
		Title: "Sintel.2010.1080p.WEB-DL", InfoHash: hashA, Seeders: 12, Leechers: 3,
		Sources: []indexer.Result{{
			IndexerID: "limetorrents", Title: "Sintel.2010.1080p.WEB-DL", InfoHash: hashA,
			TorrentURL: "https://cache.example.org/torrent/AAAA.torrent?key=secret",
		}},
	}
	id, err := AddRelease(t.Context(), &fakeSearcher{}, eng, log, "sintel s01e02", release.Group{Title: "Sintel"}, r)
	if err != nil || id != hashB {
		t.Fatalf("AddRelease = %q, %v", id, err)
	}
	if len(eng.calls) != 2 {
		t.Fatalf("calls = %+v", eng.calls)
	}
	first, second := eng.calls[0], eng.calls[1]
	if first.TorrentURL == "" || first.Magnet != "" {
		t.Errorf("first call = %+v", first)
	}
	if second.TorrentURL != "" || second.Magnet != indexer.MagnetFromInfoHash(hashA, r.Title) {
		t.Errorf("second call = %+v", second)
	}
	if second.Name != first.Name || second.Release != first.Release || second.SwarmSeeders != 12 || second.SwarmLeechers != 3 ||
		second.WantSeason != 1 || second.WantEpisode != 2 || second.InfoHash != hashA {
		t.Errorf("second call lost request fields: %+v", second)
	}
	out := buf.String()
	for _, want := range []string{"level=WARN", r.Title, "https://cache.example.org/torrent/AAAA.torrent", "unexpected EOF", "magnet link built from the info-hash"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
	if strings.Contains(out, "secret") || strings.Count(out, "\n") != 1 {
		t.Errorf("log = %s", out)
	}
}

func TestAddReleaseUsesRequestInfoHash(t *testing.T) {
	eng := &scriptedAdder{answer: failTorrentFiles}
	r := release.Release{Title: "Sintel", InfoHash: hashA, Sources: []indexer.Result{{TorrentURL: "https://a.example/x.torrent"}}}
	if id, err := AddRelease(t.Context(), &fakeSearcher{}, eng, nil, "sintel", release.Group{}, r); err != nil || id != hashB {
		t.Fatalf("AddRelease = %q, %v", id, err)
	}
	if len(eng.calls) != 2 || eng.calls[1].Magnet != indexer.MagnetFromInfoHash(hashA, "Sintel") {
		t.Errorf("calls = %+v", eng.calls)
	}
}

func TestAddReleaseTriesOtherTorrentFilesFirst(t *testing.T) {
	eng := &scriptedAdder{answer: func(n int, req torrent.AddRequest) (torrent.ID, error) {
		if n == 1 {
			return "", unreadable(req.TorrentURL)
		}
		return hashC, nil
	}}
	r := release.Release{Title: "Big.Buck.Bunny.2008", InfoHash: hashA, Sources: []indexer.Result{
		{InfoHash: hashA, Magnet: indexer.MagnetFromInfoHash(hashA, "x"), TorrentURL: "https://a.example/1.torrent"},
		{InfoHash: hashA, TorrentURL: "https://a.example/1.torrent"},
		{InfoHash: hashA, TorrentURL: "https://b.example/2.torrent"},
	}}
	id, err := AddRelease(t.Context(), &fakeSearcher{}, eng, nil, "big buck bunny", release.Group{}, r)
	if err != nil || id != hashC {
		t.Fatalf("AddRelease = %q, %v", id, err)
	}
	if len(eng.calls) != 2 || eng.calls[0].TorrentURL != "https://a.example/1.torrent" ||
		eng.calls[1].TorrentURL != "https://b.example/2.torrent" || eng.calls[1].Magnet != "" {
		t.Errorf("calls = %+v", eng.calls)
	}
}

func TestAddReleaseFallbackOrder(t *testing.T) {
	eng := &scriptedAdder{answer: func(_ int, req torrent.AddRequest) (torrent.ID, error) {
		if req.TorrentURL != "" {
			return "", unreadable(req.TorrentURL)
		}
		return "", errors.New("engine refused")
	}}
	magnet := indexer.MagnetFromInfoHash(hashA, "Sintel")
	r := release.Release{Title: "Sintel", InfoHash: hashA, Sources: []indexer.Result{
		{TorrentURL: "https://a.example/1.torrent"},
		{Magnet: magnet},
		{TorrentURL: "https://b.example/2.torrent"},
	}}
	_, err := AddRelease(t.Context(), &fakeSearcher{}, eng, nil, "sintel", release.Group{}, r)
	if err == nil || !strings.HasPrefix(err.Error(), unreadable("https://a.example/1.torrent").Error()) || !errors.Is(err, torrent.ErrTorrentFile) {
		t.Fatalf("err = %v", err)
	}
	var got []string
	for _, c := range eng.calls {
		got = append(got, c.TorrentURL+c.Magnet)
	}
	want := []string{"https://a.example/1.torrent", "https://b.example/2.torrent", magnet}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("tried %q, want %q", got, want)
	}
}

func TestAddReleaseAllLinksFailReturnsFirstError(t *testing.T) {
	eng := &scriptedAdder{answer: func(_ int, req torrent.AddRequest) (torrent.ID, error) {
		if req.TorrentURL != "" {
			return "", unreadable(req.TorrentURL)
		}
		return "", errors.New("engine refused the magnet")
	}}
	r := release.Release{Title: "Sintel", Sources: []indexer.Result{
		{TorrentURL: "https://a.example/1.torrent"},
		{TorrentURL: "https://b.example/2.torrent", InfoHash: hashA},
	}}
	_, err := AddRelease(t.Context(), &fakeSearcher{}, eng, nil, "sintel", release.Group{}, r)
	first := unreadable("https://a.example/1.torrent").Error()
	if err == nil || !strings.HasPrefix(err.Error(), first) || !strings.Contains(err.Error(), "engine refused the magnet") {
		t.Fatalf("err = %v", err)
	}
	if len(eng.calls) != 3 {
		t.Errorf("calls = %+v", eng.calls)
	}

	onlyFiles := &scriptedAdder{answer: failTorrentFiles}
	r.Sources[1].InfoHash = ""
	_, err = AddRelease(t.Context(), &fakeSearcher{}, onlyFiles, nil, "sintel", release.Group{}, r)
	if err == nil || err.Error() != first || len(onlyFiles.calls) != 2 {
		t.Errorf("err = %v after %d calls", err, len(onlyFiles.calls))
	}
}

func TestAddReleaseOtherErrorsAreNotRetried(t *testing.T) {
	r := release.Release{Title: "Sintel", InfoHash: hashA, Sources: []indexer.Result{
		{TorrentURL: "https://a.example/1.torrent", InfoHash: hashA},
		{TorrentURL: "https://b.example/2.torrent"},
	}}
	for _, cause := range []error{errors.New("unsafe file path in torrent"), context.Canceled, torrent.ErrClosed} {
		eng := &scriptedAdder{answer: func(int, torrent.AddRequest) (torrent.ID, error) { return "", cause }}
		if _, err := AddRelease(t.Context(), &fakeSearcher{}, eng, nil, "sintel", release.Group{}, r); !errors.Is(err, cause) || err.Error() != cause.Error() || len(eng.calls) != 1 {
			t.Errorf("%v: err = %v after %d calls", cause, err, len(eng.calls))
		}
	}
}

func TestAddReleaseStopsWhenContextDone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	eng := &scriptedAdder{answer: func(_ int, req torrent.AddRequest) (torrent.ID, error) {
		cancel()
		return "", unreadable(req.TorrentURL)
	}}
	r := release.Release{Title: "Sintel", InfoHash: hashA, Sources: []indexer.Result{{TorrentURL: "https://a.example/1.torrent", InfoHash: hashA}}}
	_, err := AddRelease(ctx, &fakeSearcher{}, eng, nil, "sintel", release.Group{}, r)
	if !errors.Is(err, torrent.ErrTorrentFile) || !errors.Is(err, context.Canceled) || len(eng.calls) != 1 {
		t.Errorf("err = %v after %d calls", err, len(eng.calls))
	}
}

func TestAddReleaseMagnetIsNotRetried(t *testing.T) {
	magnet := indexer.MagnetFromInfoHash(hashA, "Sintel") + "&tr=udp%3A%2F%2Ft"
	eng := &scriptedAdder{answer: func(int, torrent.AddRequest) (torrent.ID, error) {
		return "", fmt.Errorf("%w: from a misbehaving engine", torrent.ErrTorrentFile)
	}}
	r := release.Release{Title: "Sintel", InfoHash: hashA, Sources: []indexer.Result{
		{Magnet: magnet, InfoHash: hashA},
		{TorrentURL: "https://a.example/1.torrent"},
	}}
	if _, err := AddRelease(t.Context(), &fakeSearcher{}, eng, nil, "sintel", release.Group{}, r); err == nil || len(eng.calls) != 1 || eng.calls[0].Magnet != magnet {
		t.Errorf("err = %v, calls = %+v", err, eng.calls)
	}
}
