//go:build windows

package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/drivers/agents"
)

// TestAssistantDelegateChild stands in for two local text-only clients. It
// verifies the data that actually reached the child over the Windows pipe.
func TestAssistantDelegateChild(t *testing.T) {
	index := slices.Index(os.Args, "--")
	if index < 0 || index+1 >= len(os.Args) {
		return
	}
	id := os.Args[index+1]
	raw, err := io.ReadAll(os.Stdin)
	items, readErr := os.ReadDir(".")
	if err != nil || readErr != nil || len(items) != 0 || strings.Contains(strings.Join(os.Args, " "), "outline") {
		os.Exit(20)
	}
	_, input, ok := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	var p prompt
	if !ok || json.Unmarshal([]byte(input), &p) != nil || p.Task != "outline" || len(p.Previous) != 1 || p.Previous[0] != (Exchange{"topic", "prior answer"}) {
		os.Exit(21)
	}
	switch {
	case len(p.Sources) == 1 && id == "pi" && p.Sources[0] == (inputDoc{"a.txt", "first fact"}):
		fmt.Print("A")
	case len(p.Sources) == 1 && id == "kiro-cli" && p.Sources[0] == (inputDoc{"b.txt", "second fact"}):
		fmt.Print("B")
	case len(p.Sources) == 2 && id == "pi" && p.Sources[0].Content == "A" && p.Sources[1].Content == "B":
		fmt.Print("first draft")
	case len(p.Sources) == 2 && id == "kiro-cli" && p.Draft == "first draft" && p.Sources[0].Content == "first fact" && p.Sources[1].Content == "second fact":
		fmt.Print("checked")
	default:
		os.Exit(22)
	}
	os.Exit(0)
}

func TestAssistantDelegateConversationAndReview(t *testing.T) {
	bin, data, docs := t.TempDir(), t.TempDir(), t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", bin)
	t.Setenv("APPDATA", bin)
	t.Setenv("LOCALAPPDATA", bin)
	t.Setenv("PATH", bin)
	t.Setenv("PATHEXT", ".EXE;.BAT;.CMD")
	for _, id := range []string{"pi", "kiro-cli"} {
		batch := "@echo off\r\n\"" + exe + "\" -test.run=^TestAssistantDelegateChild$ -- " + id + " %*\r\n"
		if err := os.WriteFile(filepath.Join(bin, id+".cmd"), []byte(batch), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var sources []Source
	for _, d := range registry.InstalledDelegates() {
		if !strings.EqualFold(filepath.Dir(d.Path), bin) {
			t.Fatalf("unexpected delegate %s", d.Path)
		}
		sources = append(sources, DelegateSource(d, data))
	}
	if len(sources) != 2 || !sources[0].CLI || !sources[1].CLI {
		t.Fatalf("bad catalog length %d", len(sources))
	}
	first, second := filepath.Join(docs, "a.txt"), filepath.Join(docs, "b.txt")
	for p, value := range map[string]string{first: "first fact", second: "second fact", filepath.Join(docs, "unselected.txt"): "omit"} {
		if err := os.WriteFile(p, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rt := NewRuntime()
	rt.SetSources(sources)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	task := Task{Request: Request{Instruction: "outline", Chat: true, Paths: []string{first, second}, Prior: []Exchange{{"topic", "prior answer"}}, Engine: sources[0].ID, Reviewer: sources[1].ID}}
	err = rt.prepare(ctx, &task, func(Phase, string) error { return nil })
	if err != nil || task.Current.Result != "checked" || task.Current.Calls != 4 {
		t.Fatalf("result=%q calls=%d err=%v", task.Current.Result, task.Current.Calls, err)
	}
	// A scheduled run cannot silently switch to a different shim.
	if err := os.Remove(sources[0].Target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sources[0].Target+".cmd", []byte("@echo wrong\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sources[0].Generate(ctx, "system", "outline"); !errors.Is(err, ErrCLI) {
		t.Fatalf("removed delegate returned %v", err)
	}
	if items, err := os.ReadDir(filepath.Join(data, "temp")); err != nil || len(items) != 0 {
		t.Fatalf("leftover %v %v", items, err)
	}
}
