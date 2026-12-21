package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/StatPan/datapan-cli/internal/cli"
)

func main() {
	schemaPath := flag.String("schema", "schemas/datapan.registry-consumer-smoke-receipt.v1.schema.json", "path to receipt JSON schema")
	receiptPath := flag.String("receipt", "", "path to observed consumer smoke receipt JSON")
	maxAge := flag.Duration("max-age", 600*time.Second, "maximum allowed receipt age relative to current UTC time")
	flag.Parse()

	if *receiptPath == "" {
		fmt.Fprintln(os.Stderr, "error: --receipt is required")
		os.Exit(2)
	}

	admittedAt := time.Now().UTC()
	if err := cli.ValidateObservedRegistryConsumerSmokeReceiptFile(*schemaPath, *receiptPath, admittedAt, *maxAge); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	out := map[string]any{
		"ok":          true,
		"receipt":     *receiptPath,
		"admitted_at": admittedAt.Format(time.RFC3339),
		"max_age":     maxAge.String(),
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(encoded))
}
