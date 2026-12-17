package agent

import (
	"mime"
	"net/http"
	"path/filepath"

	"qdpanel/internal/httpx"
)

func (a *Agent) handleFileDownload(w http.ResponseWriter, r *http.Request) {
	f, info, err := a.files.OpenDownload(r.URL.Query().Get("path"))
	if err != nil {
		httpx.StatusErr(w, http.StatusBadRequest, codeFor(err), err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(info.Name())}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (a *Agent) handleFileUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<30)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		httpx.Err(w, http.StatusBadRequest, "invalid upload: "+err.Error())
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		httpx.Err(w, http.StatusBadRequest, "missing file field: "+err.Error())
		return
	}
	defer file.Close()
	res, err := a.files.SaveUpload(r.URL.Query().Get("dir"), hdr.Filename, file)
	if err != nil {
		httpx.Err(w, codeFor(err), err.Error())
		return
	}
	httpx.OK(w, res)
}
