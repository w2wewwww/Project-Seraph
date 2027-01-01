// seraph-master is a bounded public-data decoder for the Android manager.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"seraph.local/android/server-kit/internal/mastersync"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) < 2 {
		return fmt.Errorf("master-command-required")
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ContinueOnError)
	input := fs.String("input", "", "catalog input")
	native := fs.String("native", "", "actual native payload")
	metadata := fs.String("metadata", "", "actual metadata payload")
	output := fs.String("output", "", "output file")
	request := fs.String("request", "", "manager-private fetch request")
	lock := fs.String("lock", "", "private cache directory shared with fetch")
	if err := fs.Parse(os.Args[2:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("master-unexpected-arguments")
	}
	var value any
	switch os.Args[1] {
	case "fetch":
		_, err := mastersync.Fetch(*request, *output)
		return err
	case "verify":
		if *lock != "" {
			release, err := mastersync.LockDirectory(*lock)
			if err != nil {
				return err
			}
			defer release()
		}
		b, err := os.ReadFile(*input)
		if err != nil {
			return err
		}
		var result mastersync.Result
		if err = json.Unmarshal(b, &result); err != nil {
			return err
		}
		if !result.Complete {
			return fmt.Errorf("master-result-incomplete")
		}
		return mastersync.ValidateCandidate(*output, &result)
	case "bundle":
		b, err := os.ReadFile(*input)
		if err != nil {
			return err
		}
		var table mastersync.CatalogTable
		plan, err := os.ReadFile(*request)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(plan, &table); err != nil {
			return err
		}
		assets, err := mastersync.BundleTextAssets(b, table.Bundle.CRC)
		if err != nil {
			return err
		}
		schemaBytes, err := os.ReadFile(*metadata)
		if err != nil {
			return err
		}
		var schema mastersync.Schema
		if err = json.Unmarshal(schemaBytes, &schema); err != nil {
			return err
		}
		decoded, err := mastersync.DecodeTable(assets[table.Name], table.Name, &schema)
		if err != nil {
			return err
		}
		return os.WriteFile(*output, decoded.Bytes, 0600)
	case "schema":
		n, err := os.ReadFile(*native)
		if err != nil {
			return err
		}
		m, err := os.ReadFile(*metadata)
		if err != nil {
			return err
		}
		value, err = mastersync.SchemaFromProgram(n, m)
		if err != nil {
			return err
		}
	case "catalog":
		b, err := os.ReadFile(*input)
		if err != nil {
			return err
		}
		value, err = mastersync.ParseCatalog(b)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("master-command-unsupported")
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if *output == "" {
		fmt.Println(string(b))
		return nil
	}
	return os.WriteFile(*output, append(b, '\n'), 0600)
}
