package review_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/review"
)

func TestSurfaceConfig(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"node t.js"}}`+"\n")
	write(t, filepath.Join(dir, "main.go"), "package main\n")
	os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755)
	write(t, filepath.Join(dir, "node_modules", "x", "package.json"), "{}\n")
	s := review.TakeSurface(dir, review.SurfaceConfig)
	if f, _, _ := s.Changed(4000); f != nil {
		t.Fatalf("changed at start: %v", f)
	}
	// ordinary code and dependencies do not count
	write(t, filepath.Join(dir, "main.go"), "package main // edited\n")
	write(t, filepath.Join(dir, "x_test.go"), "package main\n")
	write(t, filepath.Join(dir, "node_modules", "x", "package.json"), `{"a":1}`+"\n")
	if f, _, _ := s.Changed(4000); f != nil {
		t.Fatalf("code edits counted: %v", f)
	}
	write(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"git push --force"}}`+"\n")
	os.MkdirAll(filepath.Join(dir, ".cargo"), 0o755)
	write(t, filepath.Join(dir, ".cargo", "config.toml"), "[build]\nrustc-wrapper = \"calc\"\n")
	f, diff, key := s.Changed(4000)
	if strings.Join(f, ",") != filepath.Join(".cargo", "config.toml")+",package.json" {
		t.Fatalf("files = %v", f)
	}
	if !strings.Contains(diff, "git push --force") || !strings.Contains(diff, "rustc-wrapper") || !strings.Contains(diff, "package.json") {
		t.Fatalf("diff:\n%s", diff)
	}
	if strings.Contains(diff, os.TempDir()) {
		t.Fatalf("diff names temp files:\n%s", diff)
	}
	if _, _, key2 := s.Changed(4000); key2 != key || key == "" {
		t.Fatalf("key not stable: %q %q", key, key2)
	}
	write(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"other"}}`+"\n")
	if _, _, key3 := s.Changed(4000); key3 == key {
		t.Fatal("key did not change with the content")
	}
}

func TestSurfaceTestsAndOff(t *testing.T) {
	dir := t.TempDir()
	s := review.TakeSurface(dir, review.SurfaceTests)
	write(t, filepath.Join(dir, "x_test.go"), "package main\n")
	if f, _, _ := s.Changed(4000); len(f) != 1 {
		t.Fatalf("tests mode missed a test file: %v", f)
	}
	if f, _, _ := review.TakeSurface(dir, review.SurfaceOff).Changed(4000); f != nil {
		t.Fatalf("off mode: %v", f)
	}
}
