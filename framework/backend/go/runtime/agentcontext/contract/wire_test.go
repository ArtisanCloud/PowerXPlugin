package contract

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFrozenCatalog(t *testing.T) {
	_, err := load()
	require.NoError(t, err)
	for _, role := range []string{"service", "provider"} {
		data, err := os.ReadFile("../testdata/" + role + ".json")
		require.NoError(t, err)
		var cases map[string]map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(data, &cases))
		for op, pair := range cases {
			name := role + ":" + op
			_, ok := Lookup(name)
			require.True(t, ok, name)
			require.NoError(t, Decode(name, pair["input"], nil), name)
			require.NoError(t, Decode(name+".output", pair["output"], nil), name)
		}
	}
	data, err := os.ReadFile("../testdata/invalid.json")
	require.NoError(t, err)
	var bad [][3]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &bad))
	require.Len(t, bad, 18)
	for _, row := range bad {
		var name string
		require.NoError(t, json.Unmarshal(row[1], &name))
		index, err := load()
		require.NoError(t, err)
		require.NotNil(t, index.rules[name], name)
		require.Error(t, Decode(name, row[2], nil), name)
	}
	for _, raw := range []string{`{"a":1,"\u0061":2}`, `[{"a":0,"a":1}]`, `{}{}`, `[1e400]`, `9007199254740992`} {
		_, err := StrictJSON([]byte(raw))
		require.Error(t, err)
	}
}
