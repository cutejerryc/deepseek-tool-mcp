package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/markdown"
)

func TestSaveDocument(t *testing.T) {
	dir := t.TempDir()
	const rawURL = "https://a.example/x"
	const md = "# T\n\nbody\n"

	sf, err := saveDocument(dir, rawURL, md)
	if err != nil {
		t.Fatalf("saveDocument: %v", err)
	}
	sum := sha256.Sum256([]byte(rawURL))
	wantPath := filepath.Join(dir, hex.EncodeToString(sum[:8])+".md")
	if sf.Path != wantPath {
		t.Errorf("Path = %q, want %q", sf.Path, wantPath)
	}
	if sf.Bytes != len(md) {
		t.Errorf("Bytes = %d, want %d", sf.Bytes, len(md))
	}
	if sf.Lines != 3 {
		t.Errorf("Lines = %d, want 3", sf.Lines)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if string(data) != md {
		t.Errorf("saved content = %q, want %q", data, md)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Errorf("temporary file %q left behind", entry.Name())
		}
	}

	const newMD = "# T\n\nnew body\n"
	if _, err := saveDocument(dir, rawURL, newMD); err != nil {
		t.Fatalf("saveDocument (second write): %v", err)
	}
	data, err = os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read overwritten file: %v", err)
	}
	if string(data) != newMD {
		t.Errorf("overwritten content = %q, want %q", data, newMD)
	}
	if entries, err = os.ReadDir(dir); err != nil {
		t.Fatalf("ReadDir after overwrite: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("directory holds %d files after overwrite, want 1", len(entries))
	}
}

func TestSaveDocumentRemovesTempFileWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	const rawURL = "https://a.example/x"
	sum := sha256.Sum256([]byte(rawURL))
	target := filepath.Join(dir, hex.EncodeToString(sum[:8])+".md")
	// A directory at the target path makes os.Rename fail.
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}

	if _, err := saveDocument(dir, rawURL, "# T\n"); err == nil {
		t.Fatal("saveDocument over a directory succeeded, want a rename error")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Errorf("temporary file %q left behind after a failed save", entry.Name())
		}
	}
}

func TestSaveDocumentLinesMatchMarkdownCountLines(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name string
		text string
	}{
		{"lone CR", "a\rb\r"},
		{"unterminated final line", "a\nb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sf, err := saveDocument(dir, tt.name, tt.text)
			if err != nil {
				t.Fatalf("saveDocument: %v", err)
			}
			if want := markdown.CountLines(tt.text); sf.Lines != want {
				t.Errorf("Lines = %d, want markdown.CountLines = %d", sf.Lines, want)
			}
		})
	}
}

func TestSaveLineUsesNormalizedURL(t *testing.T) {
	dir := t.TempDir()
	line := saveLine(dir, "https://A.example/x#frag", "# T\n")
	sum := sha256.Sum256([]byte("https://a.example/x"))
	want := filepath.Join(dir, hex.EncodeToString(sum[:8])+".md")
	if !strings.HasPrefix(line, "Saved: ") {
		t.Errorf("saveLine = %q, want a Saved: line", line)
	}
	if !strings.Contains(line, want) {
		t.Errorf("saveLine = %q, want a line naming %q", line, want)
	}
}

func TestCleanupSaved(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := now.Add(-25 * time.Hour)

	write := func(name, text string, mod time.Time) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
		return path
	}

	oldSaved := write("0123456789abcdef.md", "old", old)
	freshSaved := write("fedcba9876543210.md", "new", now.Add(-time.Hour))
	oldNotes := write("notes.md", "notes", old)
	upperCase := write("ABCDEF0123456789.md", "upper", old)

	// A directory whose name matches the saved-file pattern is not a file.
	matchingDir := filepath.Join(dir, "1111222233334444.md")
	if err := os.Mkdir(matchingDir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", matchingDir, err)
	}
	if err := os.Chtimes(matchingDir, old, old); err != nil {
		t.Fatalf("chtimes %s: %v", matchingDir, err)
	}

	if err := cleanupSaved(dir, 24*time.Hour, now); err != nil {
		t.Fatalf("cleanupSaved: %v", err)
	}
	if _, err := os.Stat(oldSaved); !os.IsNotExist(err) {
		t.Errorf("cleanup kept the expired saved file %s", oldSaved)
	}
	for _, kept := range []string{freshSaved, oldNotes, upperCase, matchingDir} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("cleanup removed %s: %v", kept, err)
		}
	}

	if err := cleanupSaved(filepath.Join(dir, "missing"), 24*time.Hour, now); err != nil {
		t.Errorf("cleanupSaved on a missing directory: %v", err)
	}
}

func TestCleanupSavedSkipsSymlinks(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := now.Add(-25 * time.Hour)

	// Positive control: an expired regular saved file is removed.
	oldSaved := filepath.Join(dir, "0123456789abcdef.md")
	if err := os.WriteFile(oldSaved, []byte("old"), 0o600); err != nil {
		t.Fatalf("write old saved file: %v", err)
	}
	if err := os.Chtimes(oldSaved, old, old); err != nil {
		t.Fatalf("chtimes old saved file: %v", err)
	}

	target := filepath.Join(dir, "target.md")
	if err := os.WriteFile(target, []byte("target"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	// The target's own mtime is past the TTL: an implementation that follows
	// the link and judges it by its target would delete it.
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatalf("chtimes target: %v", err)
	}
	link := filepath.Join(dir, "fedcba9876543210.md")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("os.Symlink is not permitted on this system: %v", err)
	}

	if err := cleanupSaved(dir, 24*time.Hour, now); err != nil {
		t.Fatalf("cleanupSaved: %v", err)
	}
	if _, err := os.Stat(oldSaved); !os.IsNotExist(err) {
		t.Errorf("cleanup kept the expired saved file %s", oldSaved)
	}
	for _, kept := range []string{link, target} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("cleanup removed %s: %v", kept, err)
		}
	}
}

func TestMCPFetchSave(t *testing.T) {
	t.Run("saves the page and names the file", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		cfg := DefaultConfig()
		cfg.CacheDir = t.TempDir()
		session := newTestSession(t, newTestClient(t, apiServer.URL), cfg)

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page", "save": true})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		for _, want := range []string{
			"Saved: ",
			cfg.CacheDir,
			"(2000 bytes, 1 lines). Read or grep it with local tools for the complete text.",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("fetch text missing %q:\n%s", want, text)
			}
		}

		entries, err := os.ReadDir(cfg.CacheDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		var saved []string
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".md") {
				saved = append(saved, entry.Name())
			}
		}
		if len(saved) != 1 {
			t.Fatalf("cache directory holds %d .md files, want 1: %v", len(saved), saved)
		}
		sum := sha256.Sum256([]byte("https://example.com/page"))
		if want := hex.EncodeToString(sum[:8]) + ".md"; saved[0] != want {
			t.Errorf("saved file name = %q, want %q", saved[0], want)
		}
		data, err := os.ReadFile(filepath.Join(cfg.CacheDir, saved[0]))
		if err != nil {
			t.Fatalf("read saved file: %v", err)
		}
		if want := strings.Repeat("x", 2000); string(data) != want {
			t.Errorf("saved file holds %d bytes, want the full 2000-byte Markdown", len(data))
		}
	})

	t.Run("batch items save separately", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		cfg := DefaultConfig()
		cfg.CacheDir = t.TempDir()
		session := newTestSession(t, newTestClient(t, apiServer.URL), cfg)

		res := callTool(t, session, fetchToolName, map[string]any{
			"urls": []string{"https://example.com/page", "https://example.com/page2"},
			"save": true,
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); strings.Count(text, "Saved: ") != 2 {
			t.Errorf("fetch text has %d Saved lines, want 2:\n%s", strings.Count(text, "Saved: "), text)
		}
		entries, err := os.ReadDir(cfg.CacheDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		count := 0
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".md") {
				count++
			}
		}
		if count != 2 {
			t.Errorf("cache directory holds %d .md files, want 2", count)
		}
	})

	t.Run("outline mode saves the whole markdown", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		cfg := DefaultConfig()
		cfg.CacheDir = t.TempDir()
		session := newTestSession(t, newTestClient(t, apiServer.URL), cfg)

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/sections", "mode": "outline", "save": true})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		if text := toolText(t, res); !strings.Contains(text, "Saved: ") {
			t.Errorf("fetch text has no Saved line:\n%s", text)
		}

		sum := sha256.Sum256([]byte("https://example.com/sections"))
		path := filepath.Join(cfg.CacheDir, hex.EncodeToString(sum[:8])+".md")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read saved file: %v", err)
		}
		const want = "# Guide\n\nintro\n\n## Steps\n\nstep one\n\nstep two\n\n# API\n\napi text\n"
		if string(data) != want {
			t.Errorf("saved file holds %q (%d bytes), want the whole document Markdown (%d bytes)", data, len(data), len(want))
		}
	})

	t.Run("failed batch items are not saved", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		cfg := DefaultConfig()
		cfg.CacheDir = t.TempDir()
		session := newTestSession(t, newTestClient(t, apiServer.URL), cfg)

		res := callTool(t, session, fetchToolName, map[string]any{
			"urls": []string{"https://example.com/page", "https://example.com/missing"},
			"save": true,
		})
		if res.IsError {
			t.Fatalf("tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.Contains(text, "## [2/2] https://example.com/missing") || !strings.Contains(text, "ERROR: ") {
			t.Errorf("fetch text does not show the failed second item:\n%s", text)
		}
		if got := strings.Count(text, "Saved: "); got != 1 {
			t.Errorf("fetch text has %d Saved lines, want 1:\n%s", got, text)
		}

		entries, err := os.ReadDir(cfg.CacheDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		var saved []string
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".md") {
				saved = append(saved, entry.Name())
			}
		}
		sum := sha256.Sum256([]byte("https://example.com/page"))
		want := hex.EncodeToString(sum[:8]) + ".md"
		if len(saved) != 1 || saved[0] != want {
			t.Errorf("cache directory holds %v, want only %s", saved, want)
		}
		failedSum := sha256.Sum256([]byte("https://example.com/missing"))
		failedPath := filepath.Join(cfg.CacheDir, hex.EncodeToString(failedSum[:8])+".md")
		if _, err := os.Stat(failedPath); !os.IsNotExist(err) {
			t.Errorf("the failed URL left a saved file at %s", failedPath)
		}
	})

	t.Run("save failure is not a tool error", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		blocker := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		cfg := DefaultConfig()
		cfg.CacheDir = blocker
		session := newTestSession(t, newTestClient(t, apiServer.URL), cfg)

		res := callTool(t, session, fetchToolName, map[string]any{"url": "https://example.com/page", "save": true})
		if res.IsError {
			t.Fatalf("a save failure became a tool error: %s", toolText(t, res))
		}
		text := toolText(t, res)
		if !strings.Contains(text, "Save failed: ") {
			t.Errorf("fetch text has no save failure line:\n%s", text)
		}
		if !strings.Contains(text, "Bytes 0–2000 of 2000 (100%)") {
			t.Errorf("the page was not rendered after the save failure:\n%s", text)
		}
	})

	t.Run("annotations", func(t *testing.T) {
		_, apiServer := newFakeAPI(t)
		session := newTestSession(t, newTestClient(t, apiServer.URL))

		tools, err := session.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("ListTools: %v", err)
		}
		seen := map[string]bool{}
		for _, tool := range tools.Tools {
			switch tool.Name {
			case fetchToolName:
				seen[tool.Name] = true
				if tool.Annotations == nil {
					t.Fatalf("%s has no annotations", fetchToolName)
				}
				if tool.Annotations.ReadOnlyHint {
					t.Errorf("%s Annotations.ReadOnlyHint = true, want false", fetchToolName)
				}
			case searchToolName:
				seen[tool.Name] = true
				if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
					t.Errorf("%s Annotations.ReadOnlyHint = false, want true", searchToolName)
				}
			}
		}
		if !seen[fetchToolName] || !seen[searchToolName] {
			t.Errorf("tools = %v, want %s and %s", seen, searchToolName, fetchToolName)
		}
	})
}
