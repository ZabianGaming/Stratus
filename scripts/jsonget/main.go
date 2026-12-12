// Command jsonget prints one string value from a JSON file by dotted path
// (build scripts only; avoids depending on jq on CI runners).
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func main() {
	b, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, k := range strings.Split(os.Args[2], ".") {
		m, ok := v.(map[string]any)
		if !ok {
			fmt.Fprintln(os.Stderr, "no such key:", os.Args[2])
			os.Exit(1)
		}
		v = m[k]
	}
	s, ok := v.(string)
	if !ok {
		fmt.Fprintln(os.Stderr, "not a string:", os.Args[2])
		os.Exit(1)
	}
	fmt.Print(s)
}
