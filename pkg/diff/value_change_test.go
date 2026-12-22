package diff

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/stretchr/testify/assert"
)

func TestTypeValueChange(t *testing.T) {
	for _, tc := range []struct {
		old, new string
		expected valueChange
	}{
		{"character varying(10)", "character varying(20)", valueChangeNone},
		{"character varying(10)", "text", valueChangeNone},
		{"text", "character varying", valueChangeNone},
		{"numeric(10,2)", "numeric", valueChangeNone},
		{"timestamp(3) without time zone", "timestamp without time zone", valueChangeNone},
		{"integer", "bigint", valueChangeKeepsDistinct},
		{"bigint", "integer", valueChangeKeepsDistinct},
		{"integer", "numeric(10,2)", valueChangeKeepsDistinct},
		{"numeric(10,2)", "numeric(12,4)", valueChangeKeepsDistinct},
		{"uuid", "text", valueChangeKeepsDistinct},
		{"character varying(20)", "character varying(10)", valueChangeReplaces},
		{"text", "character varying(10)", valueChangeReplaces},
		{"character varying(10)", "character(20)", valueChangeReplaces},
		{"numeric(10,2)", "numeric(10,1)", valueChangeReplaces},
		{"numeric", "numeric(10,2)", valueChangeReplaces},
		{"integer", "numeric(3,-2)", valueChangeReplaces},
		{"numeric", "integer", valueChangeReplaces},
		{"bigint", "double precision", valueChangeReplaces},
		{"double precision", "text", valueChangeReplaces},
		{"timestamp with time zone", "date", valueChangeReplaces},
		{"text", "integer", valueChangeReplaces},
	} {
		t.Run(tc.old+" to "+tc.new, func(t *testing.T) {
			assert.Equal(t, tc.expected, typeValueChange(schema.Column{Type: tc.old}, schema.Column{Type: tc.new}))
		})
	}
}
