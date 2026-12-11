// Command fdcfixture extracts a small representative fixture from a large
// FDC JSON zip archive. The fixture is committed to the repository so
// importer/harness tests can run against real data shapes without the
// multi-gigabyte source archives.
//
// The sample is stratified and deterministic: the first rows of the archive
// plus a fixed-seed evenly-spaced stride sample, plus (optionally) rows
// whose GTIN appears in a caller-supplied list file — used to guarantee the
// fixture covers catalog-overlapping products.
//
// Usage:
//
//	go run ./tools/fdcfixture -archive in.zip -out fixture.json \
//	  [-first 25] [-stride-sample 100] [-gtins overlap.txt]
//
// Output is plain JSON with the same root key as the source archive.
package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
)

func main() {
	archive := flag.String("archive", "", "path to FDC JSON zip")
	out := flag.String("out", "", "output fixture JSON path")
	first := flag.Int("first", 25, "always include the first N rows")
	stride := flag.Int("stride-sample", 100, "include N evenly spaced rows across the archive (approximate — uses streaming stride)")
	gtinFile := flag.String("gtins", "", "optional file of GTIN strings (one per line) whose rows must be included")
	flag.Parse()
	if *archive == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "error: -archive and -out are required")
		os.Exit(2)
	}

	wanted := map[string]bool{}
	if *gtinFile != "" {
		data, err := os.ReadFile(*gtinFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: read gtins: %v\n", err)
			os.Exit(1)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if g := strings.TrimSpace(line); g != "" {
				wanted[g] = true
			}
		}
	}

	zr, err := zip.OpenReader(*archive)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: open zip: %v\n", err)
		os.Exit(1)
	}
	defer zr.Close()
	rc, err := zr.File[0].Open()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: open entry: %v\n", err)
		os.Exit(1)
	}
	defer rc.Close()

	dec := json.NewDecoder(rc)
	if _, err := dec.Token(); err != nil {
		fmt.Fprintf(os.Stderr, "error: open token: %v\n", err)
		os.Exit(1)
	}
	tok, err := dec.Token()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: root key: %v\n", err)
		os.Exit(1)
	}
	rootKey := tok.(string)
	if _, err := dec.Token(); err != nil { // '['
		fmt.Fprintf(os.Stderr, "error: array open: %v\n", err)
		os.Exit(1)
	}

	var selected []json.RawMessage
	var idx int
	// The stride aims at roughly stride-sample rows over an estimated row
	// count; branded archives are ~434k rows, foundation/sr much smaller —
	// compute stride length from a rough archive-size heuristic.
	estRows := int(zr.File[0].UncompressedSize64 / 7300) // branded averages ~7.3KB/row
	strideLen := 1
	if estRows > *stride {
		strideLen = estRows / *stride
	}
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			fmt.Fprintf(os.Stderr, "error: decode row %d: %v\n", idx, err)
			os.Exit(1)
		}
		take := idx < *first || (strideLen > 0 && idx%strideLen == 0)
		if len(wanted) > 0 && !take {
			var probe struct {
				GtinUpc string `json:"gtinUpc"`
			}
			if err := json.Unmarshal(raw, &probe); err == nil && wanted[probe.GtinUpc] {
				take = true
			}
		}
		if take {
			selected = append(selected, raw)
		}
		idx++
	}
	fmt.Fprintf(os.Stderr, "scanned %d rows, selected %d\n", idx, len(selected))

	var buf bytes.Buffer
	buf.WriteString("{\"" + rootKey + "\": [\n")
	for i, raw := range selected {
		if i > 0 {
			buf.WriteString(",\n")
		}
		buf.Write(raw)
	}
	buf.WriteString("\n]}\n")
	if err := os.WriteFile(*out, buf.Bytes(), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: write: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%.1f KiB)\n", *out, float64(buf.Len())/1024)
}
