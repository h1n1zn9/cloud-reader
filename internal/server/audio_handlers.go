package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"cloud-reader/internal/library"
)

type audioTrackMeta struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	Title     string `json:"title"`
	Size      int64  `json:"size"`
	MIME      string `json:"mime"`
	StreamURL string `json:"streamUrl"`
	TimingURL string `json:"timingUrl,omitempty"`
}

type audioMetaResponse struct {
	BookID   string           `json:"bookId"`
	Title    string           `json:"title"`
	CoverURL string           `json:"coverUrl"`
	Tracks   []audioTrackMeta `json:"tracks"`
}

var audioPrefixRe = regexp.MustCompile(`(?i)^(?:(?:(?:v|vol\.?|c|ch\.?|ep\.?)\d+|\d+)[_\s.-]+)+`)

func audioMimeByExt(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".m4a", ".m4b":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".ogg":
		return "audio/ogg"
	case ".opus":
		return "audio/opus"
	case ".mp3":
		return "audio/mpeg"
	case ".aac":
		return "audio/aac"
	case ".wav":
		return "audio/wav"
	default:
		return "application/octet-stream"
	}
}

func cleanAudioTrackTitle(name string) string {
	base := strings.TrimSpace(strings.TrimSuffix(name, path.Ext(name)))
	if base == "" {
		return name
	}
	if cleaned := strings.TrimSpace(audioPrefixRe.ReplaceAllString(base, "")); cleaned != "" {
		return cleaned
	}
	return base
}

func (s *Server) handleAudioMeta(w http.ResponseWriter, r *http.Request, book library.Book) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if book.Type != "audiobook" {
		http.NotFound(w, r)
		return
	}
	assets := make(map[string]string, len(book.AssetFiles))
	for k, v := range book.AssetFiles {
		assets[strings.ToLower(k)] = v
	}
	escapedID := url.PathEscape(book.ID)
	tracks := make([]audioTrackMeta, 0, len(book.AudioFiles))
	for i, af := range book.AudioFiles {
		tm := audioTrackMeta{
			Index: i, Name: af.Name, Title: cleanAudioTrackTitle(af.Name), Size: af.Size,
			MIME: audioMimeByExt(af.Name), StreamURL: fmt.Sprintf("/api/books/%s/audio/stream/%d", escapedID, i),
		}
		if assets[strings.ToLower(strings.TrimSuffix(af.Name, path.Ext(af.Name))+".timing.json")] != "" {
			tm.TimingURL = fmt.Sprintf("/api/books/%s/audio/timing/%d", escapedID, i)
		}
		tracks = append(tracks, tm)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=60")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_ = json.NewEncoder(w).Encode(audioMetaResponse{
		BookID: book.ID, Title: book.Title,
		CoverURL: fmt.Sprintf("/api/books/%s/cover", escapedID), Tracks: tracks,
	})
}

func (s *Server) handleAudioStream(w http.ResponseWriter, r *http.Request, book library.Book, idxStr string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if book.Type != "audiobook" {
		http.NotFound(w, r)
		return
	}
	idx, err := strconv.Atoi(idxStr)
	if err != nil || idx < 0 || idx >= len(book.AudioFiles) {
		http.NotFound(w, r)
		return
	}
	track := book.AudioFiles[idx]
	mimeType := audioMimeByExt(track.Name)
	switch book.Source {
	case "local":
		f, err := os.Open(track.ID)
		if err != nil {
			if os.IsNotExist(err) {
				http.NotFound(w, r)
			} else {
				http.Error(w, "failed to open audio file", http.StatusInternalServerError)
			}
			return
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil || stat.IsDir() {
			http.NotFound(w, r)
			return
		}
		setAssetHeaders(w, mimeType)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, track.Name, stat.ModTime(), f)
	case "gdrive":
		w.Header().Set("ETag", makeBookETag("audio", track.ID, book.ModifiedTime))
		s.serveGDriveAudioStream(w, r, track, mimeType)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveGDriveAudioStream(w http.ResponseWriter, r *http.Request, track library.ImageRef, mimeType string) {
	rng := r.Header.Get("Range")
	if r.Method == "HEAD" {
		w.Header().Set("Accept-Ranges", "bytes")
		setAssetHeaders(w, mimeType)
		if track.Size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(track.Size, 10))
			w.WriteHeader(200)
			return
		}
		rng = "bytes=0-0"
	}
	if s.drive == nil {
		http.Error(w, "gdrive client unavailable", http.StatusServiceUnavailable)
		return
	}
	resp, err := s.drive.OpenRangeStream(r.Context(), track.ID, rng)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(r.Context().Err(), context.Canceled) {
			return
		}
		log.Printf("audio stream open failed (file=%s): %v", track.ID, err)
		http.Error(w, "failed to open upstream audio stream", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			w.Header().Set("Content-Range", cr)
		}
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if resp.StatusCode == http.StatusNotFound {
		http.NotFound(w, r)
		return
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		log.Printf("audio stream upstream status %d (file=%s)", resp.StatusCode, track.ID)
		http.Error(w, "upstream audio stream error", http.StatusBadGateway)
		return
	}
	setAssetHeaders(w, mimeType)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if r.Method == "HEAD" {
		size := resp.ContentLength
		if resp.StatusCode == 206 {
			_, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
			size, _ = strconv.ParseInt(total, 10, 64)
		}
		if size > 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}
		w.WriteHeader(200)
		return
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	} else if resp.StatusCode == http.StatusOK && track.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(track.Size, 10))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, resp.Body); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(r.Context().Err(), context.Canceled) {
			return
		}
		log.Printf("audio stream copy interrupted (file=%s): %v", track.ID, err)
	}
}

const maxAudioTimingBytes = 4 << 20

func findTrackTimingAsset(book library.Book, trackName string) (string, bool) {
	if len(book.AssetFiles) == 0 {
		return "", false
	}
	base := strings.TrimSuffix(trackName, path.Ext(trackName))
	want := base + ".timing.json"
	for k, ref := range book.AssetFiles {
		if ref != "" && strings.EqualFold(k, want) {
			return ref, true
		}
	}
	return "", false
}

func (s *Server) handleAudioTiming(w http.ResponseWriter, r *http.Request, book library.Book, idxStr string) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return
	}
	if book.Type != "audiobook" {
		http.NotFound(w, r)
		return
	}
	idx, err := strconv.Atoi(idxStr)
	if err != nil || idx < 0 || idx >= len(book.AudioFiles) {
		http.NotFound(w, r)
		return
	}
	assetRef, ok := findTrackTimingAsset(book, book.AudioFiles[idx].Name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	etag := makeBookETag("timing", book.ID, book.AudioFiles[idx].ID, book.ModifiedTime, assetRef)
	key := "timing-" + strings.Trim(etag, "\"")
	w.Header().Set("ETag", etag)
	if checkETagMatch(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(304)
		return
	}
	var data []byte
	if s.store != nil {
		data, _ = s.store.ReadMetaCache(key)
	}
	if len(data) > maxAudioTimingBytes || !json.Valid(data) {
		switch book.Source {
		case "local":
			var f *os.File
			f, err = os.Open(assetRef)
			if err == nil {
				defer f.Close()
				data, err = io.ReadAll(io.LimitReader(f, maxAudioTimingBytes+1))
			}
			if err != nil {
				http.NotFound(w, r)
				return
			}
		case "gdrive":
			if s.drive == nil {
				http.Error(w, "gdrive client unavailable", http.StatusServiceUnavailable)
				return
			}
			resp, err := s.drive.OpenRangeStream(r.Context(), assetRef, "")
			if err != nil {
				http.Error(w, "failed to fetch timing", http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				http.Error(w, "upstream timing error", http.StatusBadGateway)
				return
			}
			data, err = io.ReadAll(io.LimitReader(resp.Body, maxAudioTimingBytes+1))
			if err != nil {
				http.Error(w, "failed to read timing", http.StatusBadGateway)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		if int64(len(data)) > maxAudioTimingBytes || !json.Valid(data) {
			http.Error(w, "invalid timing", http.StatusBadGateway)
			return
		}
		if s.store != nil {
			s.store.WriteMetaCache(key, data)
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	setAssetHeaders(w, "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if r.Method != "HEAD" {
		_, _ = w.Write(data)
	}
}
