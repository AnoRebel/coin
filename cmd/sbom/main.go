// Command sbom writes an SPDX 2.3 document for the current Go module graph.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/anorebel/anorebelcoin/internal/sbom"
)

func main() {
	name := flag.String("name", "", "document name, usually arne-<version>")
	out := flag.String("out", "", "output file (default stdout)")
	flag.Parse()

	if *name == "" {
		fmt.Fprintln(os.Stderr, "sbom: -name is required")
		os.Exit(2)
	}
	modules, err := listModules()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sbom:", err)
		os.Exit(1)
	}
	doc := sbom.Build(modules, *name, created())
	if *out == "" {
		err = sbom.Write(os.Stdout, doc)
	} else {
		var file *os.File
		file, err = os.Create(*out)
		if err == nil {
			err = sbom.Write(file, doc)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sbom:", err)
		os.Exit(1)
	}
}

// listModules decodes the JSON stream from `go list -m -json all`.
func listModules() ([]sbom.Module, error) {
	cmd := exec.Command("go", "list", "-m", "-json", "all")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var modules []sbom.Module
	decoder := json.NewDecoder(stdout)
	for {
		var module sbom.Module
		if err := decoder.Decode(&module); err == io.EOF {
			break
		} else if err != nil {
			_ = cmd.Wait()
			return nil, err
		}
		modules = append(modules, module)
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return modules, nil
}

// created honours SOURCE_DATE_EPOCH so release SBOMs are reproducible.
func created() time.Time {
	if raw := os.Getenv("SOURCE_DATE_EPOCH"); raw != "" {
		if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return time.Unix(seconds, 0).UTC()
		}
	}
	return time.Now().UTC()
}
