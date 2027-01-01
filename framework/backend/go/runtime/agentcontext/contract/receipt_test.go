package contract

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestEmbeddedFreeze(t *testing.T) {
	listing, err := os.ReadFile("core-034.SHA256SUMS")
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(listing)) != ManifestSHA256 {
		t.Fatal("034_MANIFEST_CHANGED", err)
	}
	var embedded, samples int
	for _, line := range strings.Split(strings.TrimSpace(string(listing)), "\n") {
		digest, file, ok := strings.Cut(line, "  ./")
		if !ok {
			t.Fatal("034_ENTRY_INVALID")
		}
		var b []byte
		switch {
		case file == "contracts/openapi.yaml":
			b, err = os.ReadFile("schemas/openapi.yaml")
		case strings.HasPrefix(file, "contracts/"):
			b, err = schemas.ReadFile("schemas/" + strings.TrimPrefix(file, "contracts/"))
			embedded++
		case strings.HasPrefix(file, "fixtures/"):
			b, err = os.ReadFile("../testdata/" + strings.TrimPrefix(file, "fixtures/"))
			samples++
		default:
			continue
		}
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != digest {
			t.Fatal(file, err)
		}
	}
	entries, err := schemas.ReadDir("schemas")
	if err != nil || embedded != len(entries) || embedded != 16 || samples != 12 {
		t.Fatal(embedded, samples, err)
	}
}

func TestReceiptRules(t *testing.T) {
	type pair struct {
		Response json.RawMessage `json:"response"`
	}
	var data struct {
		All      pair              `json:"reject_all"`
		Some     pair              `json:"reject_some"`
		Replay   pair              `json:"replay"`
		Existing pair              `json:"reject_existing"`
		Invalid  []json.RawMessage `json:"invalid"`
	}
	raw, err := os.ReadFile("../testdata/revision-zero.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &data); err != nil || len(data.Invalid) != 6 {
		t.Fatal(err, len(data.Invalid))
	}
	check := func(b []byte, decision, manual bool) {
		t.Helper()
		for name, want := range map[string]bool{"receipt": decision, "provider:DecideChange.output": decision, "receipt.Manual": manual, "provider:SaveManual.output": manual} {
			var got Receipt
			if err := Decode(name, b, &got); (err == nil) != want {
				t.Fatalf("%s want=%v err=%v", name, want, err)
			}
		}
	}
	for _, entry := range []pair{data.All, data.Some, data.Replay, data.Existing} {
		check(entry.Response, true, false)
	}
	for _, bad := range data.Invalid {
		check(bad, false, false)
	}
	var receipt Receipt
	if err = Decode("receipt", data.Some.Response, &receipt); err != nil || receipt.Change == nil || len(receipt.Change.Items) != 2 {
		t.Fatal(err)
	}
	statuses := []string{"pending", "confirmed", "rejected", "expired", "conflicted"}
	for _, left := range statuses {
		for _, right := range statuses {
			receipt.Change.Items[0].Status, receipt.Change.Items[1].Status = left, right
			valid := left == "rejected" && (right == "pending" || right == "rejected") || left == "pending" && right == "rejected"
			b, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			check(b, valid, false)
		}
	}
	// A manual save always commits a fact and cannot carry a candidate.
	if err = Decode("receipt", data.Some.Response, &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.Revision = 1
	receipt.RevisionUUIDs = []string{receipt.ReceiptUUID}
	b, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	check(b, true, false)
	receipt.Change = nil
	b, err = json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	check(b, true, true)
}
