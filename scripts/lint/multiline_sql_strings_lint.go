package main

import (
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func main() {
	var rootCmd = &cobra.Command{
		Use:   "multiline-sql-strings-lint",
		Short: "Lints multiline sql strings, replacing tabs with spaces",
	}
	dirPath := rootCmd.Flags().String("dir", "./internal/migration_acceptance_tests", "Directory path containing files to process")
	fix := rootCmd.Flags().Bool("fix", false, "Apply changes (without this flag, only shows what would change)")
	rootCmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !*fix {
			fmt.Println("Running in dry-run mode. Use --fix to apply changes.")
		}

		var filesRequiringChanges []string
		if err := filepath.Walk(*dirPath, func(path string, info fs.FileInfo, err error) error {
			if err != nil {
				return err
			}

			fi, err := os.Stat(path)
			if err != nil {
				return fmt.Errorf("os.Stat: %w", err)
			}

			if fi.IsDir() {
				return nil
			}

			cr, err := processFile(path, *fix)
			if err != nil {
				return fmt.Errorf("processFile: %w", err)
			}
			if cr {
				filesRequiringChanges = append(filesRequiringChanges, path)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("filepath.Walk: %w", err)
		}

		if len(filesRequiringChanges) == 0 {
			fmt.Println("No changes required!")
			return nil
		}

		verb := "require changes"
		if *fix {
			verb = "fixed"
		}
		fmt.Printf("The following files %s:\n", verb)
		for _, f := range filesRequiringChanges {
			fmt.Printf(" - %s\n", f)
		}
		if !*fix {
			//	Return a non-zero exit code, since the linter failed, and fixes could not be applied.
			os.Exit(1)
		}
		return nil
	}
	if err := rootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

// processFile replaces tabs with spaces inside multi-line raw string literals (the sql strings of the tests). It will
// return if changes need to be made and an error if any occurred. If fix is false, the files won't be updated.
func processFile(filePath string, fix bool) (bool, error) {
	if filepath.Ext(filePath) != ".go" {
		return false, nil
	}
	source, err := os.ReadFile(filePath)
	if err != nil {
		return false, fmt.Errorf("reading source file: %w", err)
	}
	fixed, changesRequired, err := replaceTabsInRawStrings(source)
	if err != nil {
		return false, fmt.Errorf("%s: %w", filePath, err)
	}
	if !fix || !changesRequired {
		return changesRequired, nil
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return false, fmt.Errorf("os.Stat: %w", err)
	}
	return true, os.WriteFile(filePath, fixed, info.Mode().Perm())
}

// replaceTabsInRawStrings replaces each tab with four spaces on the lines strictly between the first and the last line
// of every raw string literal that spans lines. The first and the last line also hold Go code, whose indentation is
// tabs, so they are left as written. Literals are found by Go's own scanner, so a backtick inside a comment or an
// interpreted string, an empty literal and several literals on one line need no special case.
func replaceTabsInRawStrings(source []byte) (fixed []byte, changed bool, err error) {
	fileSet := token.NewFileSet()
	file := fileSet.AddFile("", fileSet.Base(), len(source))
	var scanErr error
	var lexer scanner.Scanner
	lexer.Init(file, source, func(position token.Position, message string) {
		if scanErr == nil {
			scanErr = fmt.Errorf("%s: %s", position, message)
		}
	}, scanner.ScanComments)

	fixed = make([]byte, 0, len(source))
	copied := 0
	for {
		position, tok, literal := lexer.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.STRING || literal[0] != '`' {
			continue
		}
		firstLineEnd := strings.IndexByte(literal, '\n')
		lastLineStart := strings.LastIndexByte(literal, '\n')
		if firstLineEnd < 0 || firstLineEnd == lastLineStart {
			continue
		}
		start := file.Offset(position) + firstLineEnd
		end := file.Offset(position) + lastLineStart
		interior := string(source[start:end])
		if !strings.Contains(interior, "\t") {
			continue
		}
		changed = true
		fixed = append(fixed, source[copied:start]...)
		fixed = append(fixed, strings.ReplaceAll(interior, "\t", "    ")...)
		copied = end
	}
	if scanErr != nil {
		return nil, false, scanErr
	}
	return append(fixed, source[copied:]...), changed, nil
}
