package admin

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"inkalibi/internal/auth"
	"inkalibi/internal/look"
)

// bodyLimit is the request body cap: sound uploads get their own limits,
// everything else maxBody.
func bodyLimit(r *http.Request) int64 {
	if strings.HasPrefix(r.URL.Path, "/admin/api/sounds/packs/") {
		switch {
		case r.Method == http.MethodPut:
			return look.MaxFile
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/zip"):
			return look.MaxZip
		}
	}
	if strings.HasPrefix(r.URL.Path, "/admin/api/packs") {
		return maxPackBody
	}
	if r.Method == http.MethodPost && r.URL.Path == "/admin/api/economy/items/upload" {
		return maxUploadBytes
	}
	return maxBody
}

// uploadTypes are the Content-Types accepted for a single sound upload. The
// stored type is always decided by the file's magic bytes.
var uploadTypes = map[string]bool{
	"audio/mpeg": true, "audio/mp3": true, "audio/ogg": true, "application/ogg": true,
	"audio/wav": true, "audio/x-wav": true, "audio/wave": true, "audio/vnd.wave": true,
	"application/octet-stream": true,
}

var zipTypes = map[string]bool{
	"application/zip": true, "application/x-zip-compressed": true, "application/x-zip": true,
	"application/octet-stream": true,
}

func typeOK(r *http.Request, allowed map[string]bool) bool {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return true
	}
	mt, _, err := mime.ParseMediaType(ct)
	return err == nil && allowed[strings.ToLower(mt)]
}

// uploadReadTimeout replaces the server-wide ReadTimeout for authenticated
// sound uploads: a 100 MB zip over a slow link takes minutes.
const uploadReadTimeout = 20 * time.Minute

// longRead lifts the connection read deadline for an upload body. It only
// runs after the admin session check, so unauthenticated clients never get
// a long deadline. (Unsupported writers, e.g. in tests, are ignored.)
func longRead(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadReadTimeout))
}

// tooBig answers 413 up front when the declared body length is over limit.
func tooBig(w http.ResponseWriter, r *http.Request, limit int64) bool {
	if r.ContentLength > limit {
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large")
		return true
	}
	return false
}

// readUpload reads a single sound upload body (capped by MaxBytesReader at
// look.MaxFile, so at most 10 MiB is held in memory).
func readUpload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if tooBig(w, r, look.MaxFile) {
		return nil, false
	}
	longRead(w)
	var b []byte
	var err error
	if r.ContentLength > 0 { // known length (≤ MaxFile): one exact allocation
		b = make([]byte, r.ContentLength)
		_, err = io.ReadFull(r.Body, b)
	} else {
		b, err = io.ReadAll(r.Body)
	}
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large")
		} else {
			writeErr(w, http.StatusBadRequest, "bad_request")
		}
		return nil, false
	}
	if len(b) == 0 {
		writeErr(w, http.StatusBadRequest, "bad_request")
		return nil, false
	}
	return b, true
}

// writeLookErr maps *look.Error to its status/code; anything else is a 500.
func (h *handler) writeLookErr(w http.ResponseWriter, err error) {
	var le *look.Error
	if errors.As(err, &le) {
		writeErr(w, le.Status, le.Code)
		return
	}
	h.log.Error("admin: look error", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal")
}

func (h *handler) handleLook(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.ops.LookAdmin())
}

func (h *handler) handleSetLook(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AvatarStyle *string `json:"avatarStyle"`
		Animation   *string `json:"animation"`
		SoundPack   *string `json:"soundPack"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	if err := h.ops.SetLook(body.AvatarStyle, body.Animation, body.SoundPack); err != nil {
		h.writeLookErr(w, err)
		return
	}
	h.log.Info("admin look changed", "ip", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, h.ops.LookAdmin())
}

func (h *handler) handleCreatePack(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body, false) {
		return
	}
	id, err := h.ops.CreateSoundPack(body.Name)
	if err != nil {
		h.writeLookErr(w, err)
		return
	}
	h.log.Info("admin sound pack created", "pack", id, "ip", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// packPath validates the {id} (and {event}) path values.
func packPath(w http.ResponseWriter, r *http.Request, needEvent bool) (id, event string, ok bool) {
	id = r.PathValue("id")
	if !look.ValidID(id) || id == look.Builtin {
		writeErr(w, http.StatusNotFound, "not_found")
		return "", "", false
	}
	event = r.PathValue("event")
	if (needEvent || event != "") && !look.ValidEvent(event) {
		writeErr(w, http.StatusBadRequest, "bad_event")
		return "", "", false
	}
	return id, event, true
}

func (h *handler) handlePutSound(w http.ResponseWriter, r *http.Request) {
	id, event, ok := packPath(w, r, true)
	if !ok {
		return
	}
	if !typeOK(r, uploadTypes) {
		writeErr(w, http.StatusUnsupportedMediaType, "unsupported_type")
		return
	}
	data, ok := readUpload(w, r)
	if !ok {
		return
	}
	if err := h.ops.PutSound(id, event, data); err != nil {
		h.writeLookErr(w, err)
		return
	}
	h.log.Info("admin sound uploaded", "pack", id, "event", event, "bytes", len(data), "ip", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, h.ops.LookAdmin())
}

func (h *handler) handlePutZip(w http.ResponseWriter, r *http.Request) {
	id, _, ok := packPath(w, r, false)
	if !ok {
		return
	}
	if !typeOK(r, zipTypes) {
		writeErr(w, http.StatusUnsupportedMediaType, "unsupported_type")
		return
	}
	if tooBig(w, r, look.MaxZip) {
		return
	}
	longRead(w)
	// The body (capped at look.MaxZip by MaxBytesReader) is streamed to a
	// temp file on the data volume, never read into memory.
	res, err := h.ops.PutSoundZip(id, r.Body)
	if err != nil {
		h.writeLookErr(w, err)
		return
	}
	h.log.Info("admin sound zip uploaded", "pack", id, "added", len(res.Added), "ip", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, res)
}

func (h *handler) handleDeleteSound(w http.ResponseWriter, r *http.Request) {
	id, event, ok := packPath(w, r, false)
	if !ok {
		return
	}
	if err := h.ops.DeleteSound(id, event); err != nil {
		h.writeLookErr(w, err)
		return
	}
	h.log.Info("admin sound deleted", "pack", id, "event", event, "ip", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, h.ops.LookAdmin())
}
