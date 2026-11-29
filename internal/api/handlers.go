package api

import (
	"context"
	"net/http"
)

// MCPPath is where the MCP endpoint is served when Options.MCP is set.
const MCPPath = "/mcp"

func (s *Server) routes(mcp http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/v1/status", s.status)
	mux.HandleFunc("GET /api/v1/config", s.config)
	mux.HandleFunc("GET /api/v1/indexers", s.indexers)
	mux.HandleFunc("POST /api/v1/search", s.search)
	mux.HandleFunc("POST /api/v1/grab", s.grab)
	mux.HandleFunc("GET /api/v1/downloads", s.listDownloads)
	mux.HandleFunc("POST /api/v1/downloads", s.addDownload)
	mux.HandleFunc("GET /api/v1/downloads/{id}", s.getDownload)
	mux.HandleFunc("DELETE /api/v1/downloads/{id}", s.removeDownload)
	mux.HandleFunc("POST /api/v1/downloads/{id}/pause", s.pause)
	mux.HandleFunc("POST /api/v1/downloads/{id}/resume", s.resume)
	mux.HandleFunc("POST /api/v1/downloads/{id}/subtitles", s.subtitles)
	mux.HandleFunc("POST /api/v1/downloads/{id}/move", s.move)
	if mcp != nil {
		mux.Handle(MCPPath, s.mcpStream(mcp))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint, or not with this method")
	})
	return mux
}

// fail writes the answer for an error of a Server method or of the core.
func (s *Server) fail(w http.ResponseWriter, err error) {
	writeAPIError(w, s.asError(err))
}

// pathID reads and checks the {id} of the request path.
func (s *Server) pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return "", false
	}
	return string(id), true
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	out, _ := s.Status(r.Context())
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	out, err := s.Config(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) indexers(w http.ResponseWriter, r *http.Request) {
	out, _ := s.Indexers(r.Context())
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	var req SearchRequest
	if err := decodeBody(r, &req, false); err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.Search(r.Context(), req)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) grab(w http.ResponseWriter, r *http.Request) {
	var req GrabRequest
	if err := decodeBody(r, &req, false); err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.Grab(r.Context(), req)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listDownloads(w http.ResponseWriter, r *http.Request) {
	list, _ := s.ListDownloads(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"downloads": list})
}

func (s *Server) addDownload(w http.ResponseWriter, r *http.Request) {
	var req AddRequest
	if err := decodeBody(r, &req, false); err != nil {
		s.fail(w, err)
		return
	}
	d, err := s.AddDownload(r.Context(), req)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]Download{"download": d})
}

func (s *Server) getDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	d, err := s.GetDownload(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]Download{"download": d})
}

func (s *Server) control(w http.ResponseWriter, r *http.Request, op func(context.Context, string) (Download, error)) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	if err := decodeBody(r, &struct{}{}, true); err != nil {
		s.fail(w, err)
		return
	}
	d, err := op(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]Download{"download": d})
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request)  { s.control(w, r, s.PauseDownload) }
func (s *Server) resume(w http.ResponseWriter, r *http.Request) { s.control(w, r, s.ResumeDownload) }

func (s *Server) removeDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		DeleteFiles bool `json:"delete_files"`
	}
	if err := decodeBody(r, &req, true); err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.RemoveDownload(r.Context(), id, req.DeleteFiles)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) subtitles(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Languages []string `json:"languages"`
	}
	if err := decodeBody(r, &req, true); err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.FetchSubtitles(r.Context(), id, req.Languages)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

func (s *Server) move(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	var req MoveRequest
	if err := decodeBody(r, &req, false); err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.MoveDownload(r.Context(), id, req)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
