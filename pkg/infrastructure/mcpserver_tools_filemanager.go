package infrastructure

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"stackyrd/pkg/utils"
)

func (m *MCPServer) FmResolve(rel string) (string, error) {
	eff := m.resolveEffective()
	eff.mu.RLock()
	root := eff.FmRoot
	deny := eff.fileManagerDeny
	eff.mu.RUnlock()
	if root == "" {
		root = "."
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	rel = filepath.Clean(rel)
	if filepath.IsAbs(rel) {
		rel = strings.TrimPrefix(rel, "/")
	}
	if FmPathDenied(rel, root, deny) {
		return "", fmt.Errorf("path denied by filemanager policy: %s", rel)
	}
	joined := filepath.Join(root, rel)
	absJoined, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	if absJoined != root && !strings.HasPrefix(absJoined, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes filemanager root: %s", rel)
	}
	if FmPathDenied(absJoined, absJoined, deny) {
		return "", fmt.Errorf("path denied by filemanager policy: %s", rel)
	}
	// Canonicalize symlinks and re-check root prefix (symlink escape).
	real, err := filepath.EvalSymlinks(absJoined)
	if err != nil {
		real = absJoined
	}
	if real != root && !strings.HasPrefix(real, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes filemanager root via symlink: %s", rel)
	}
	return absJoined, nil
}

func FmPathDenied(rel, abs string, deny []string) bool {
	relSlash := filepath.ToSlash(filepath.Clean(rel))
	base := filepath.Base(relSlash)
	absSlash := filepath.ToSlash(abs)
	for _, d := range deny {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if strings.HasSuffix(d, "/") {
			pre := strings.TrimSuffix(d, "/")
			if relSlash == pre || strings.HasPrefix(relSlash, pre+"/") {
				return true
			}
			if absSlash == pre || strings.HasPrefix(absSlash, pre+"/") || strings.Contains(absSlash, "/"+pre+"/") {
				return true
			}
			continue
		}
		if matched, _ := path.Match(d, base); matched {
			return true
		}
		if matched, _ := path.Match(d, relSlash); matched {
			return true
		}
		if !strings.Contains(d, "*") && (base == d || relSlash == d) {
			return true
		}
		if !strings.Contains(d, "*") && (absSlash == d || strings.HasPrefix(absSlash, d+"/") || strings.Contains(absSlash, "/"+d+"/")) {
			return true
		}
	}
	return false
}

func (m *MCPServer) toolFileManagerResult(args map[string]any) (string, bool) {
	eff := m.resolveEffective()
	eff.mu.RLock()
	enabled := eff.FmEnabled
	eff.mu.RUnlock()
	if !enabled {
		return `{"error":"filemanager disabled — set mcp.filemanager_enabled=true"}`, true
	}
	s := m.toolFileManager(args)
	isErr := strings.Contains(s, `"error":`)
	return s, isErr
}

func (m *MCPServer) toolFileManager(args map[string]any) string {
	action := strings.ToLower(strings.TrimSpace(argString(args, "action")))
	if action == "" {
		action = strings.ToLower(strings.TrimSpace(argString(args, "op")))
	}
	rel := strings.TrimSpace(argString(args, "path"))
	if rel == "" {
		rel = "."
	}
	eff := m.resolveEffective()
	eff.mu.RLock()
	maxUpload := eff.fmMaxUpload
	thumbMax := eff.fmThumbMaxBytes
	thumbSize := eff.fmThumbSize
	readOnly := eff.fileManagerReadOnly
	eff.mu.RUnlock()
	if maxUpload <= 0 {
		maxUpload = 20971520
	}
	if thumbMax <= 0 {
		thumbMax = 10 << 20
	}
	if thumbSize < 32 {
		thumbSize = 32
	}
	if thumbSize > 512 {
		thumbSize = 512
	}
	if v, ok := args["size"]; ok {
		switch n := v.(type) {
		case float64:
			if s := int(n); s >= 32 && s <= 512 {
				thumbSize = s
			}
		case int:
			if n >= 32 && n <= 512 {
				thumbSize = n
			}
		}
	}
	mutating := map[string]bool{"write": true, "create": true, "save": true, "mkdir": true, "mkdirs": true, "delete": true, "rm": true, "remove": true, "upload": true, "rename": true, "move": true, "mv": true}
	if readOnly && mutating[action] {
		return marshalJSON(map[string]any{"error": "filemanager is read-only", "path": rel, "action": action})
	}
	switch action {
	case "list", "ls", "dir":
		return m.fmList(rel)
	case "read", "cat":
		enc := strings.ToLower(strings.TrimSpace(argString(args, "encoding")))
		return m.fmRead(rel, enc)
	case "write", "create", "save":
		content := argString(args, "content")
		enc := strings.ToLower(strings.TrimSpace(argString(args, "encoding")))
		mkdirParents := false
		if v, ok := args["mkdir_parents"]; ok {
			if b, ok := v.(bool); ok {
				mkdirParents = b
			}
		}
		return m.fmWrite(rel, content, enc, mkdirParents, maxUpload)
	case "mkdir", "mkdirs":
		parents := true
		if v, ok := args["mkdir_parents"]; ok {
			if b, ok := v.(bool); ok {
				parents = b
			}
		}
		return m.fmMkdir(rel, parents)
	case "stat", "attributes", "info":
		return m.fmStat(rel)
	case "delete", "rm", "remove":
		recursive := false
		if v, ok := args["recursive"]; ok {
			if b, ok := v.(bool); ok {
				recursive = b
			}
		}
		return m.fmDelete(rel, recursive)
	case "upload":
		content := argString(args, "content")
		return m.fmUpload(rel, content, maxUpload)
	case "download":
		return m.fmDownload(rel, maxUpload)
	case "thumbnail", "thumb":
		return m.fmThumbnail(rel, thumbMax, thumbSize)
	case "rename", "move", "mv":
		dest := strings.TrimSpace(argString(args, "dest"))
		if dest == "" {
			dest = strings.TrimSpace(argString(args, "destination"))
		}
		if dest == "" {
			return `{"error":"param 'dest' is required for rename"}`
		}
		return m.fmRename(rel, dest)
	default:
		return marshalJSON(map[string]any{"error": "unknown filemanager action: " + action, "allowed": []string{"list", "read", "write", "mkdir", "stat", "delete", "upload", "download", "thumbnail", "rename"}})
	}
}

func (m *MCPServer) fmList(rel string) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	info, err := os.Stat(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if !info.IsDir() {
		return m.fmStat(rel)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		fi, _ := e.Info()
		item := map[string]any{
			"name":     e.Name(),
			"path":     filepath.Join(rel, e.Name()),
			"is_dir":   e.IsDir(),
			"mode":     "",
			"size":     int64(0),
			"mod_time": "",
		}
		if fi != nil {
			item["size"] = fi.Size()
			item["mode"] = fi.Mode().String()
			item["mod_time"] = fi.ModTime().Format(time.RFC3339)
			item["is_dir"] = fi.IsDir()
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != "" {
			item["ext"] = ext
		}
		if !e.IsDir() && fi != nil && fi.Size() < 10<<20 {
			if _, err := utils.DetectImageFormat(abs + string(os.PathSeparator) + e.Name()); err == nil {
				item["is_image"] = true
			}
		}
		out = append(out, item)
	}
	root, _ := m.FmResolve(".")
	return marshalJSON(map[string]any{"path": rel, "abs": abs, "root": root, "count": len(out), "entries": out})
}

func (m *MCPServer) fmRead(rel, enc string) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if fi.IsDir() {
		return m.fmList(rel)
	}
	if fi.Size() > 10<<20 && enc != "base64" {
		return marshalJSON(map[string]any{"error": "file too large for text read (use base64/download, max 10MB for text)", "path": rel, "size": fi.Size()})
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if enc == "base64" {
		return marshalJSON(map[string]any{"path": rel, "size": fi.Size(), "encoding": "base64", "content": base64.StdEncoding.EncodeToString(data), "mime": detectMime(abs, data)})
	}
	if !isText(data) {
		return marshalJSON(map[string]any{"path": rel, "size": fi.Size(), "encoding": "base64", "content": base64.StdEncoding.EncodeToString(data), "mime": detectMime(abs, data), "note": "binary detected, returned as base64"})
	}
	return marshalJSON(map[string]any{"path": rel, "size": fi.Size(), "encoding": "text", "content": string(data), "mime": detectMime(abs, data)})
}

func (m *MCPServer) fmWrite(rel, content, enc string, mkdirParents bool, maxUpload int64) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if fi, lerr := os.Lstat(abs); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return marshalJSON(map[string]any{"error": "refusing to write through symlink", "path": rel})
	}
	var data []byte
	if enc == "base64" {
		if content == "" {
			data = []byte{}
		} else {
			d, err := base64.StdEncoding.DecodeString(content)
			if err != nil {
				if d2, err2 := base64.URLEncoding.DecodeString(content); err2 == nil {
					d = d2
				} else {
					return marshalJSON(map[string]any{"error": "invalid base64: " + err.Error(), "path": rel})
				}
			}
			data = d
		}
	} else {
		data = []byte(content)
	}
	if int64(len(data)) > maxUpload {
		return marshalJSON(map[string]any{"error": fmt.Sprintf("content exceeds max upload %d bytes", maxUpload), "path": rel, "size": len(data)})
	}
	dir := filepath.Dir(abs)
	if mkdirParents {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
		}
	} else {
		if _, err := os.Stat(dir); err != nil {
			return marshalJSON(map[string]any{"error": "parent dir does not exist (use mkdir_parents=true)", "path": rel, "dir": dir})
		}
	}
	if err := os.WriteFile(abs, data, 0600); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	return marshalJSON(map[string]any{"path": rel, "abs": abs, "size": len(data), "written": true})
}

func (m *MCPServer) fmMkdir(rel string, parents bool) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	var mkErr error
	if parents {
		mkErr = os.MkdirAll(abs, 0700)
	} else {
		mkErr = os.Mkdir(abs, 0700)
	}
	if mkErr != nil {
		return marshalJSON(map[string]any{"error": mkErr.Error(), "path": rel})
	}
	return marshalJSON(map[string]any{"path": rel, "abs": abs, "created": true})
}

func (m *MCPServer) fmStat(rel string) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	out := map[string]any{
		"path":     rel,
		"abs":      abs,
		"name":     fi.Name(),
		"is_dir":   fi.IsDir(),
		"size":     fi.Size(),
		"mode":     fi.Mode().String(),
		"perm":     fmt.Sprintf("%04o", fi.Mode().Perm()),
		"mod_time": fi.ModTime().Format(time.RFC3339),
	}
	if !fi.IsDir() {
		ext := strings.ToLower(filepath.Ext(abs))
		out["ext"] = ext
		out["mime"] = mimeByExt(ext)
		if data, err := os.ReadFile(abs); err == nil && len(data) > 0 {
			out["mime_detected"] = detectMime(abs, data)
			if w, h, err := imageDimensionsFromBytes(data); err == nil {
				out["width"] = w
				out["height"] = h
				out["is_image"] = true
			}
		}
		if fi.Size() < 10<<20 {
			if _, err := utils.DetectImageFormat(abs); err == nil {
				out["is_image"] = true
			}
		}
	}
	return marshalJSON(out)
}

func (m *MCPServer) fmDelete(rel string, recursive bool) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	eff := m.resolveEffective()
	eff.mu.RLock()
	root := eff.FmRoot
	eff.mu.RUnlock()
	if abs == root {
		return marshalJSON(map[string]any{"error": "refusing to delete filemanager root", "path": rel})
	}
	if fi.IsDir() && !recursive {
		entries, _ := os.ReadDir(abs)
		if len(entries) > 0 {
			return marshalJSON(map[string]any{"error": "directory not empty (use recursive=true)", "path": rel, "count": len(entries)})
		}
	}
	var delErr error
	if fi.IsDir() && recursive {
		delErr = os.RemoveAll(abs)
	} else {
		delErr = os.Remove(abs)
	}
	if delErr != nil {
		return marshalJSON(map[string]any{"error": delErr.Error(), "path": rel})
	}
	return marshalJSON(map[string]any{"path": rel, "deleted": true})
}

func (m *MCPServer) fmUpload(rel, b64 string, maxUpload int64) string {
	if b64 == "" {
		return marshalJSON(map[string]any{"error": "param 'content' is required (base64)", "path": rel})
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		if d2, err2 := base64.URLEncoding.DecodeString(b64); err2 == nil {
			data = d2
			err = nil
		} else {
			return marshalJSON(map[string]any{"error": "invalid base64: " + err.Error(), "path": rel})
		}
	}
	if int64(len(data)) > maxUpload {
		return marshalJSON(map[string]any{"error": fmt.Sprintf("decoded size %d exceeds max upload %d", len(data), maxUpload), "path": rel})
	}
	if maxUpload > 50<<20 {
		maxUpload = 50 << 20
	}
	if int64(len(data)) > maxUpload {
		return marshalJSON(map[string]any{"error": fmt.Sprintf("decoded size %d exceeds hard cap %d", len(data), maxUpload), "path": rel})
	}
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if fi, lerr := os.Lstat(abs); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return marshalJSON(map[string]any{"error": "refusing to upload through symlink", "path": rel})
	}
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if err := os.WriteFile(abs, data, 0600); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	return marshalJSON(map[string]any{"path": rel, "abs": abs, "size": len(data), "uploaded": true})
}

func (m *MCPServer) fmDownload(rel string, maxUpload int64) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if fi.IsDir() {
		return marshalJSON(map[string]any{"error": "path is directory, use list", "path": rel})
	}
	if fi.Size() > maxUpload {
		return marshalJSON(map[string]any{"error": fmt.Sprintf("file size %d exceeds max upload %d", fi.Size(), maxUpload), "path": rel})
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	return marshalJSON(map[string]any{"path": rel, "size": fi.Size(), "mime": detectMime(abs, data), "encoding": "base64", "content": base64.StdEncoding.EncodeToString(data)})
}

func (m *MCPServer) fmThumbnail(rel string, maxBytes int64, size int) string {
	abs, err := m.FmResolve(rel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if fi.IsDir() {
		return marshalJSON(map[string]any{"error": "path is directory", "path": rel})
	}
	if fi.Size() > maxBytes {
		return marshalJSON(map[string]any{"error": fmt.Sprintf("file too large for thumbnail (%d > %d max)", fi.Size(), maxBytes), "path": rel, "size": fi.Size()})
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": rel})
	}
	if len(data) == 0 {
		return marshalJSON(map[string]any{"error": "empty file", "path": rel})
	}
	type decodeResult struct {
		cfg   image.Config
		format string
		err   error
	}
	decCh := make(chan decodeResult, 1)
	go func() {
		c, f, err := image.DecodeConfig(bytes.NewReader(data))
		decCh <- decodeResult{cfg: c, format: f, err: err}
	}()
	var cfg image.Config
	select {
	case res := <-decCh:
		if res.err != nil {
			return marshalJSON(map[string]any{"error": "not an image or unsupported format: " + res.err.Error(), "path": rel})
		}
		cfg = res.cfg
	case <-time.After(30 * time.Second):
		return marshalJSON(map[string]any{"error": "image decode timeout", "path": rel})
	}
	if int64(cfg.Width)*int64(cfg.Height) > 50_000_000 {
		return marshalJSON(map[string]any{"error": fmt.Sprintf("image dimensions exceed limit %dx%d", cfg.Width, cfg.Height), "path": rel})
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return marshalJSON(map[string]any{"error": "failed to decode image: " + err.Error(), "path": rel})
	}
	thumb := utils.Thumbnail(img, uint(size))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: 80}); err != nil {
		if err := png.Encode(&buf, thumb); err != nil {
			return marshalJSON(map[string]any{"error": "failed to encode thumbnail: " + err.Error(), "path": rel})
		}
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	return marshalJSON(map[string]any{"path": rel, "width": cfg.Width, "height": cfg.Height, "thumb_size": size, "thumb_bytes": buf.Len(), "mime": "image/jpeg", "encoding": "base64", "thumbnail": b64})
}

func (m *MCPServer) fmRename(srcRel, dstRel string) string {
	srcAbs, err := m.FmResolve(srcRel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": srcRel})
	}
	dstAbs, err := m.FmResolve(dstRel)
	if err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": dstRel})
	}
	if _, err := os.Stat(srcAbs); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": srcRel})
	}
	if err := os.MkdirAll(filepath.Dir(dstAbs), 0700); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": dstRel})
	}
	if err := os.Rename(srcAbs, dstAbs); err != nil {
		return marshalJSON(map[string]any{"error": err.Error(), "path": srcRel, "dest": dstRel})
	}
	return marshalJSON(map[string]any{"path": srcRel, "dest": dstRel, "renamed": true})
}

func detectMime(path string, data []byte) string {
	if len(data) > 0 {
		m := http.DetectContentType(data)
		if m != "application/octet-stream" {
			return m
		}
	}
	ext := strings.ToLower(filepath.Ext(path))
	if v := mimeByExt(ext); v != "" {
		return v
	}
	return "application/octet-stream"
}

func mimeByExt(ext string) string {
	switch ext {
	case ".txt":
		return "text/plain"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".html", ".htm":
		return "text/html"
	case ".css":
		return "text/css"
	case ".js":
		return "application/javascript"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".zip":
		return "application/zip"
	case ".go":
		return "text/x-go"
	case ".md":
		return "text/markdown"
	default:
		return ""
	}
}

func isText(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	sample := data
	if len(sample) > 8000 {
		sample = sample[:8000]
	}
	for _, b := range sample {
		if b == 0 {
			return false
		}
	}
	return true
}

func imageDimensionsFromBytes(data []byte) (int, int, error) {
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, err
	}
	return c.Width, c.Height, nil
}
