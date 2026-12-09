package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"local/wiki/internal/wiki"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	source := flag.String("source", "-", "Docmost JSONL snapshot (or - for stdin)")
	base := flag.String("base", "", "offline team-wiki-md data backup directory (optional)")
	output := flag.String("output", "", "new output directory (required)")
	host := flag.String("source-host", "", "Docmost hostname, with port if applicable, for rewriting absolute links")
	var roots []string
	flag.Func("storage", "extracted attachment root (repeat for additional roots)", func(value string) error {
		roots = append(roots, value)
		return nil
	})
	flag.Parse()
	if *output == "" || flag.NArg() != 0 || strings.Contains(*host, "/") {
		flag.Usage()
		return fmt.Errorf("provide -output and use flags for all arguments")
	}
	var input io.Reader = os.Stdin
	if *source != "-" {
		file, err := os.Open(*source)
		if err != nil {
			return err
		}
		defer file.Close()
		input = file
	}
	report, err := wiki.ImportDocmost(input, *base, *output, roots, *host)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}
