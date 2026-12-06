package mcpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// savedNameRE matches the names saveDocument creates: the first 16 hex digits
// of a SHA-256 sum and the .md extension.
var savedNameRE = regexp.MustCompile(`^[0-9a-f]{16}\.md$`)

// savedFile describes a document written to disk.
type savedFile struct {
	Path         string
	Bytes, Lines int
}

// saveDocument writes markdownText to dir and returns the saved file's path
// and size. The file name is the first 16 hex digits of the SHA-256 sum of
// url. The write goes through a temporary file in dir, so an interrupted
// write never leaves a half-written saved file, and an existing file for the
// same url is replaced.
func saveDocument(dir, url, markdownText string) (savedFile, error) {
	sum := sha256.Sum256([]byte(url))
	name := hex.EncodeToString(sum[:8]) + ".md"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return savedFile{}, fmt.Errorf("create cache directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, name+".*.tmp")
	if err != nil {
		return savedFile{}, fmt.Errorf("create temporary file: %w", err)
	}
	tmpName := tmp.Name()
	remove := true
	defer func() {
		if remove {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.WriteString(markdownText); err != nil {
		_ = tmp.Close()
		return savedFile{}, fmt.Errorf("write temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return savedFile{}, fmt.Errorf("write temporary file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return savedFile{}, fmt.Errorf("set file permissions: %w", err)
	}

	path := filepath.Join(dir, name)
	if err := os.Rename(tmpName, path); err != nil {
		return savedFile{}, fmt.Errorf("rename temporary file: %w", err)
	}
	remove = false
	return savedFile{Path: path, Bytes: len(markdownText), Lines: countLines(markdownText)}, nil
}

// countLines counts the lines of text the same way markdown.Doc.LineCount
// does: a line ends at "\n" or at a "\r" not followed by "\n", and a final
// line without a line break counts too.
func countLines(text string) int {
	count := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\n':
			count++
		case '\r':
			if i+1 == len(text) || text[i+1] != '\n' {
				count++
			}
		}
	}
	if len(text) > 0 && text[len(text)-1] != '\n' && text[len(text)-1] != '\r' {
		count++
	}
	return count
}

// saveLine writes text to the file for url and returns the header line that
// reports the result. A failed save is reported only in that line: the fetched
// page is still returned.
func saveLine(dir, url, text string) string {
	sf, err := saveDocument(dir, normalizeCacheKey(url), text)
	if err != nil {
		return "Save failed: " + err.Error()
	}
	return fmt.Sprintf("Saved: %s (%d bytes, %d lines). Read or grep it with local tools for the complete text.", sf.Path, sf.Bytes, sf.Lines)
}

// cleanupSaved removes saved documents older than ttl. Only regular files
// whose names saveDocument creates are deleted: other files keep their
// content, and directories and symbolic links are never touched. A missing
// directory is not an error.
func cleanupSaved(dir string, ttl time.Duration, now time.Time) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}

	cutoff := now.Add(-ttl)
	var errs []error
	for _, entry := range entries {
		if !savedNameRE.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// CleanupSaved removes saved documents older than ttl, measured from now. It
// runs once when the server starts.
func CleanupSaved(dir string, ttl time.Duration) error {
	return cleanupSaved(dir, ttl, time.Now())
}
