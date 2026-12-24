// Package stopstest resolves the stops of a plan in the tests, the way a person does.
package stopstest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

// Options returns the names of the options of every stop, by its object.
func Options(statements []diff.Statement) map[string][]string {
	options := make(map[string][]string)
	for _, stmt := range statements {
		if stmt.Stop() == nil {
			continue
		}
		for _, option := range stmt.Stop().Options {
			options[stmt.Stop().Object] = append(options[stmt.Stop().Object], option.Name)
		}
	}
	return options
}

// Keep returns the statements with one option in place of each stop, in the order of the plan. A choice is the
// name of an option, or the name and what a person writes in it, such as "change-type: amount::int".
func Keep(statements []diff.Statement, choices []string) ([]diff.Statement, error) {
	var kept []diff.Statement
	for _, stmt := range statements {
		if stmt.Stop() == nil {
			kept = append(kept, stmt)
			continue
		}
		if len(choices) == 0 {
			return nil, fmt.Errorf("no choice for %s; the stops in their order: %s", stmt.Stop().Object, inOrder(statements))
		}
		name, written, _ := strings.Cut(choices[0], ": ")
		choices = choices[1:]
		i := slices.IndexFunc(stmt.Stop().Options, func(o diff.StopOption) bool { return o.Name == name })
		if i < 0 {
			return nil, fmt.Errorf("%s has the options %q and not %q", stmt.Stop().Object, Options([]diff.Statement{stmt})[stmt.Stop().Object], name)
		}
		for _, s := range stmt.Stop().Options[i].Statements {
			s.DDL = strings.NewReplacer("<expression>", written, "<next value>", written).Replace(s.DDL)
			kept = append(kept, s)
		}
	}
	if len(choices) > 0 {
		return nil, fmt.Errorf("no stop for the choices %q", choices)
	}
	return kept, nil
}

func inOrder(statements []diff.Statement) string {
	var stops []string
	for _, stmt := range statements {
		if stmt.Stop() != nil {
			stops = append(stops, fmt.Sprintf("%s %q", stmt.Stop().Object, Options([]diff.Statement{stmt})[stmt.Stop().Object]))
		}
	}
	return strings.Join(stops, "; ")
}
