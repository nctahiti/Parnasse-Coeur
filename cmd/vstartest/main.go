package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/nicol/parnasse-backend/internal/vstar"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: vstartest <vstar-file> [vstar-file...]")
		os.Exit(1)
	}

	for _, path := range os.Args[1:] {
		info, err := vstar.ParseFile(path)
		if err != nil {
			fmt.Printf("ERROR %s: %v\n", path, err)
			continue
		}

		fmt.Printf("=== %s ===\n", path)
		fmt.Printf("  Version:    %s\n", info.Version)
		fmt.Printf("  Device:     %s\n", info.Device)
		fmt.Printf("  Created:    %s\n", info.CreatedAt)
		fmt.Printf("  Bigram:     %s\n", info.BigramPair)
		fmt.Printf("  Tokens:     %d\n", info.NumTokens)
		fmt.Printf("  Strokes:    %d\n", info.NumStrokes)
		fmt.Printf("  Points:     %d\n", info.NumPoints)
		fmt.Printf("  B/token:    %d\n", info.BytesPerToken)
		fmt.Printf("  File size:  %d\n", info.FileSize)

		fmt.Println("  Dimensions:", info.Dimensions)

		fmt.Println("  Head:")
		show := 5
		if len(info.Tokens) < show {
			show = len(info.Tokens)
		}
		for i := 0; i < show; i++ {
			t := info.Tokens[i]
			fmt.Printf("    [%d] dx=%-5d dy=%-5d dt=%-5d p=%-3d az=%-3d i=%-3d ps=%d h=%-3d sr=%d pr=%d\n",
				i, t.Dx, t.Dy, t.Dt, t.P, t.Az, t.I, t.Ps, t.H, t.Sr, t.Pr)
		}

		fmt.Println("  Tail:")
		for i := len(info.Tokens) - 3; i < len(info.Tokens); i++ {
			if i >= 0 {
				t := info.Tokens[i]
				fmt.Printf("    [%d] dx=%-5d dy=%-5d dt=%-5d p=%-3d az=%-3d i=%-3d ps=%d h=%-3d sr=%d pr=%d\n",
					i, t.Dx, t.Dy, t.Dt, t.P, t.Az, t.I, t.Ps, t.H, t.Sr, t.Pr)
			}
		}

		// Show text summary
		fmt.Println("  Text summary:")
		fmt.Println(info.ToText())

		// JSON pour debug
		j, _ := json.MarshalIndent(info, "  ", "  ")
		fmt.Printf("  JSON: %s\n", string(j))
	}
}
