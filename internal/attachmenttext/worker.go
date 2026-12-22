// Package attachmenttext reads an uploaded document in a disposable copy
// of this executable. The only worker inputs are the format and stdin.
package attachmenttext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"runtime/metrics"
	"time"
)

const (
	MaxInput    = 20 << 20
	MaxDuration = 30 * time.Second
	maxUnpacked = 100 << 20
	maxChars    = 1_000_000
	maxMarks    = 50_000
	maxResult   = 12 << 20
	workerFlag  = "--knovia-attachment-text"
)

type Mark struct {
	Offset    int    `json:"offset,omitempty"`
	Line      int    `json:"line,omitempty"`
	Paragraph int    `json:"paragraph,omitempty"`
	Heading   string `json:"heading,omitempty"`
	Page      int    `json:"page,omitempty"`
}

type Result struct {
	Reason string
	Text   string
	Marks  []Mark
}

// Enter before application flags, configuration, the workspace or any
// listeners are initialized. The worker never opens paths supplied by users,
// fetches resources, launches converters or writes temporary documents.
func init() {
	if len(os.Args) != 3 || os.Args[1] != workerFlag {
		return
	}
	debug.SetMemoryLimit(128 << 20)
	debug.SetMaxStack(8 << 20)
	go watchMemory()
	data, err := io.ReadAll(io.LimitReader(os.Stdin, MaxInput+1))
	if err != nil {
		os.Exit(1)
	}
	res := parse(data, os.Args[2])
	if json.NewEncoder(os.Stdout).Encode(res) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// GOMEMLIMIT is a GC target, not a ceiling. Terminate the worker on excess
// live runtime memory even if a parser is stuck inside a single operation.
func watchMemory() {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	for {
		metrics.Read(s)
		if s[0].Value.Uint64()-s[1].Value.Uint64() > 192<<20 {
			os.Exit(2)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Pass only a fixed parser identifier, never an arbitrary filename suffix.
func parserFor(ext string, data []byte) string {
	if bytes.HasPrefix(data, []byte("%PDF-")) || ext == ".pdf" {
		return ".pdf"
	}
	if ext == ".docx" {
		return ".docx"
	}
	return "text"
}

// UnsupportedFormat recognizes definite binary signatures from the first
// 512 bytes. Unknown types still go through the full text decoder.
func UnsupportedFormat(ext string, prefix []byte) bool {
	return parserFor(ext, prefix) == "text" && binaryFormat(prefix)
}

func Extract(ctx context.Context, ext string, data []byte) Result {
	if len(data) > MaxInput {
		return Result{Reason: "limit"}
	}
	ext = parserFor(ext, data)
	binary, err := os.Executable()
	if err != nil {
		return Result{Reason: "failed"}
	}
	ctx, cancel := context.WithTimeout(ctx, MaxDuration)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, workerFlag, ext)
	cmd.Env = []string{"GOMAXPROCS=2", "GORACE=atexit_sleep_ms=0"}
	cmd.Stdin = bytes.NewReader(data)
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Result{Reason: "timeout"}
		}
		return Result{Reason: "failed"}
	}
	out, readErr := io.ReadAll(io.LimitReader(pipe, maxResult+1))
	if readErr != nil || len(out) > maxResult {
		cancel()
	}
	err = cmd.Wait()
	var res Result
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return Result{Reason: "timeout"}
	case len(out) > maxResult || cmd.ProcessState.ExitCode() == 2:
		return Result{Reason: "limit"}
	case err != nil || readErr != nil || json.Unmarshal(out, &res) != nil:
		return Result{Reason: "failed"}
	}
	return res
}
