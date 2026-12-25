// Package stopstest resolves the stops of a plan in the tests, the way a person does.
package stopstest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

// stopOf returns the stop that a statement holds. A statement of the plan is a stop when nothing is said about it;
// one inside an option is not, as whoever keeps the option decides about it.
func stopOf(stmt diff.Statement, isInOption bool) *diff.Stop {
	if !isInOption {
		return stmt.Stop()
	}
	stop, _ := stmt.StoredData.(*diff.Stop)
	return stop
}

// Options returns the names of the options of every stop, by its object, with the stops inside options. A stop
// that is inside several options is there once.
func Options(statements []diff.Statement) map[string][]string {
	options := make(map[string][]string)
	addOptions(options, statements, false)
	return options
}

func addOptions(options map[string][]string, statements []diff.Statement, isInOption bool) {
	for _, stmt := range statements {
		stop := stopOf(stmt, isInOption)
		if stop == nil {
			continue
		}
		for _, option := range stop.Options {
			if !slices.Contains(options[stop.Object], option.Name) {
				options[stop.Object] = append(options[stop.Object], option.Name)
			}
			addOptions(options, option.Statements, true)
		}
	}
}

// Keep returns the statements with one option in place of each stop. The choices are a path: one for each stop in
// the order of the plan, where the stops inside a kept option come before the stops after it. A choice is the name
// of an option, or the name and what a person writes in it, such as "change-type: amount::int".
func Keep(statements []diff.Statement, choices []string) ([]diff.Statement, error) {
	kept, rest, err := keep(statements, choices, false)
	if err != nil {
		return nil, err
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("no stop for the choices %q", rest)
	}
	return kept, nil
}

func keep(statements []diff.Statement, choices []string, isInOption bool) ([]diff.Statement, []string, error) {
	var kept []diff.Statement
	for _, stmt := range statements {
		stop := stopOf(stmt, isInOption)
		if stop == nil {
			kept = append(kept, stmt)
			continue
		}
		if len(choices) == 0 {
			return nil, nil, fmt.Errorf("no choice for %s; the stops in their order: %s", stop.Object, inOrder(statements, isInOption))
		}
		name, written, _ := strings.Cut(choices[0], ": ")
		choices = choices[1:]
		i := slices.IndexFunc(stop.Options, func(o diff.StopOption) bool { return o.Name == name })
		if i < 0 {
			var names []string
			for _, option := range stop.Options {
				names = append(names, option.Name)
			}
			return nil, nil, fmt.Errorf("%s has the options %q and not %q", stop.Object, names, name)
		}
		var option []diff.Statement
		for _, s := range stop.Options[i].Statements {
			if stopOf(s, true) == nil {
				s.DDL = strings.NewReplacer("<expression>", written, "<next value>", written).Replace(s.DDL)
			}
			option = append(option, s)
		}
		inside, rest, err := keep(option, choices, true)
		if err != nil {
			return nil, nil, err
		}
		kept, choices = append(kept, inside...), rest
	}
	return kept, choices, nil
}

func inOrder(statements []diff.Statement, isInOption bool) string {
	var stops []string
	for _, stmt := range statements {
		if stop := stopOf(stmt, isInOption); stop != nil {
			var names []string
			for _, option := range stop.Options {
				names = append(names, option.Name)
			}
			stops = append(stops, fmt.Sprintf("%s %q", stop.Object, names))
		}
	}
	return strings.Join(stops, "; ")
}
