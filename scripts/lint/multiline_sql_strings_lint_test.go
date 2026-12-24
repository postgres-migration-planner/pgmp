package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProcessFileFixesOnlyTheInteriorOfMultilineRawStrings(t *testing.T) {
	for _, tc := range []struct {
		name     string
		source   string
		expected string
		changed  bool
	}{
		{
			name:     "tabs inside a multi-line literal become spaces, its first and last line stay",
			source:   "var x = []string{\n\t`\n\t\tSELECT 1;\n\t`,\n}\n",
			expected: "var x = []string{\n\t`\n        SELECT 1;\n\t`,\n}\n",
			changed:  true,
		},
		{
			// An empty literal holds one backtick pair on one line: it opens and closes nothing.
			name:     "an empty literal does not turn the Go code after it into a string",
			source:   "var x = []string{\n\t``,\n\t`\n\t\tSELECT 1;\n\t`,\n}\nfunc f() {\n\treturn\n}\n",
			expected: "var x = []string{\n\t``,\n\t`\n        SELECT 1;\n\t`,\n}\nfunc f() {\n\treturn\n}\n",
			changed:  true,
		},
		{
			name:     "two literals on one line do not turn the code between lines into a string",
			source:   "var x = []string{`a`, `b`}\nfunc f() {\n\treturn\n}\n",
			expected: "var x = []string{`a`, `b`}\nfunc f() {\n\treturn\n}\n",
		},
		{
			name:     "a backtick in a comment or an interpreted string opens no literal",
			source:   "// the `name` column\nvar y = \"`\"\nfunc f() {\n\treturn\n}\n",
			expected: "// the `name` column\nvar y = \"`\"\nfunc f() {\n\treturn\n}\n",
		},
		{
			name:     "a single-line literal is left alone",
			source:   "var z = `\tSELECT 1`\n",
			expected: "var z = `\tSELECT 1`\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cases.go")
			require.NoError(t, os.WriteFile(path, []byte(tc.source), 0o644))

			required, err := processFile(path, false)
			require.NoError(t, err)
			assert.Equal(t, tc.changed, required)
			dryRun, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.source, string(dryRun), "without --fix the file is not written")

			required, err = processFile(path, true)
			require.NoError(t, err)
			assert.Equal(t, tc.changed, required)
			fixed, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, string(fixed))

			required, err = processFile(path, true)
			require.NoError(t, err)
			assert.False(t, required, "a second pass changes nothing")
		})
	}
}
