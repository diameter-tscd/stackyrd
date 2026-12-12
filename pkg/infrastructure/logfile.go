package infrastructure

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/utils"

	"github.com/rs/zerolog"
)

type FileLogger struct {
	mu          sync.RWMutex
	basePath    string
	filename    string
	rotation    string // none | daily | size
	maxSize     int64  // size trigger in bytes when rotation == "size"
	maxFiles    int
	compress    bool
	static      bool
	currentDate string
	file        *os.File
	staticFile  *os.File // single never-rotated <filename> mirror, nil when disabled
	written     int64    // bytes written to the current dynamic file
	log         *logger.Logger
}

func init() {
	RegisterComponent("logfile", func(cfg *config.Config, l *logger.Logger) (InfrastructureComponent, error) {
		if !cfg.Log.Enabled {
			return nil, nil
		}

		basePath := cfg.Log.Path
		if !filepath.IsAbs(basePath) {
			cwd, err := os.Getwd()
			if err == nil {
				basePath = filepath.Join(cwd, basePath)
			}
		}

		if err := os.MkdirAll(basePath, 0o755); err != nil {
			return nil, err
		}

		rotation := cfg.Log.Rotation
		if rotation == "" {
			rotation = "daily"
		}

		fl := &FileLogger{
			basePath:    basePath,
			filename:    cfg.Log.Filename,
			rotation:    rotation,
			maxSize:     int64(cfg.Log.MaxSizeMB) << 20,
			maxFiles:    max(1, cfg.Log.MaxFiles),
			compress:    cfg.Log.Compress,
			static:      cfg.Log.Static,
			currentDate: time.Now().Format("2006-01-02"),
			log:         l,
		}
		if rotation != "none" {
			fl.openCurrentFile()
		}
		if fl.static {
			fl.openStaticFile()
		}
		return fl, nil
	})
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (f *FileLogger) Name() string { return "Log File" }

func (f *FileLogger) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var firstErr error
	if f.file != nil {
		firstErr = f.file.Close()
		f.file = nil
	}
	if f.staticFile != nil {
		if err := f.staticFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		f.staticFile = nil
	}
	return firstErr
}

func (f *FileLogger) GetStatus() map[string]interface{} {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return map[string]interface{}{
		"connected":    f.file != nil || f.staticFile != nil,
		"path":         f.basePath,
		"filename":     f.filename,
		"rotation":     f.rotation,
		"static":       f.static,
		"max_size_mb":  f.maxSize >> 20,
		"max_files":    f.maxFiles,
		"compress":     f.compress,
		"current_date": f.currentDate,
	}
}

func (f *FileLogger) Write(p []byte) (int, error) {
	needRotate := false
	f.mu.RLock()
	if f.needsRotation() {
		needRotate = true
	}
	f.mu.RUnlock()
	if needRotate {
		f.mu.Lock()
		if f.needsRotation() {
			f.rotateLocked()
		}
		f.mu.Unlock()
	}
	f.mu.RLock()
	if f.file == nil {
		f.mu.RUnlock()
		f.mu.Lock()
		if f.file == nil && f.rotation != "none" {
			f.openCurrentFile()
		}
		f.mu.Unlock()
		f.mu.RLock()
	}
	if f.file == nil {
		// rotation == "none": no dynamic output, static mirror only.
		f.mu.RUnlock()
		if f.staticFile != nil {
			return f.staticFile.Write(p)
		}
		return 0, os.ErrClosed
	}
	n, err := f.file.Write(p)
	if n > 0 {
		f.written += int64(n)
	}
	if err == nil && f.staticFile != nil {
		_, err = f.staticFile.Write(p)
	}
	f.mu.RUnlock()
	return n, err
}

func (f *FileLogger) WriteLevel(_ zerolog.Level, p []byte) (int, error) {
	return f.Write(p)
}

func (f *FileLogger) needsRotation() bool {
	switch f.rotation {
	case "daily":
		return time.Now().Format("2006-01-02") != f.currentDate
	case "size":
		return time.Now().Format("2006-01-02") != f.currentDate ||
			(f.maxSize > 0 && f.written >= f.maxSize)
	default:
		return false
	}
}

func (f *FileLogger) openCurrentFile() {
	dateStr := time.Now().Format("2006-01-02")
	name := filepath.Join(f.basePath, fmt.Sprintf("%s.%s", f.filename, dateStr))
	var err error
	f.file, err = os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		f.file = nil
		f.written = 0
		return
	}
	if fi, statErr := f.file.Stat(); statErr == nil {
		f.written = fi.Size()
	} else {
		f.written = 0
	}
}

// openStaticFile opens the never-rotated mirror file <filename> (e.g.
// application.log). Failure is non-fatal: dynamic logging continues and the
// problem is reported through the app logger.
func (f *FileLogger) openStaticFile() {
	sf, err := os.OpenFile(filepath.Join(f.basePath, f.filename), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		f.staticFile = nil
		f.log.Warn("failed to open static log file, continuing with rotated logs only", "path", filepath.Join(f.basePath, f.filename), "error", err)
		return
	}
	f.staticFile = sf
}

func (f *FileLogger) rotate() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rotateLocked()
}

func (f *FileLogger) rotateLocked() {
	if f.file != nil {
		f.file.Close()
		f.file = nil
	}

	oldDate := f.currentDate
	today := time.Now().Format("2006-01-02")
	compressJobs := make([][2]string, 0)
	for i := f.maxFiles - 1; i >= 0; i-- {
		var oldFile string
		if i == 0 {
			oldFile = filepath.Join(f.basePath, fmt.Sprintf("%s.%s", f.filename, oldDate))
		} else {
			oldFile = filepath.Join(f.basePath, fmt.Sprintf("%s.%d.%s", f.filename, i, oldDate))
		}

		nextFile := ""
		if i < f.maxFiles-1 {
			nextFile = filepath.Join(f.basePath, fmt.Sprintf("%s.%d.%s", f.filename, i+1, today))
		}

		if _, err := os.Stat(oldFile); os.IsNotExist(err) {
			continue
		}

		if i == 0 && oldDate != today {
			// Date-change rotation: the current file already carries the old
			// date in its name and stays as-is.
			continue
		}

		if f.compress {
			gzPath := oldFile + ".gz"
			compressJobs = append(compressJobs, [2]string{oldFile, gzPath})
		} else if nextFile != "" {
			os.Rename(oldFile, nextFile)
		}
	}

	f.currentDate = time.Now().Format("2006-01-02")
	f.openCurrentFile()
	for _, j := range compressJobs {
		src, dst := j[0], j[1]
		utils.GoSafe(f.log, func() {
			if err := f.compressFile(src, dst); err != nil {
				f.log.Error("log compression failed, keeping source file", err, "src", src)
				return
			}
			if err := os.Remove(src); err != nil {
				f.log.Warn("failed to remove compressed log source", "src", src, "error", err)
			}
		})
	}
}

func (f *FileLogger) compressFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}

	gzw := gzip.NewWriter(out)
	if _, err := io.Copy(gzw, in); err != nil {
		gzw.Close()
		os.Remove(dst)
		return err
	}
	if err := gzw.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	return out.Close()
}
