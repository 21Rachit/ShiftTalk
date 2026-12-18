package ledger

import "testing"

// must fails the test on any error, so no Ledger error is silently ignored.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// get unwraps a (value, error) result, failing the test on error.
func get[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func newMemLedger(t *testing.T) *Ledger {
	t.Helper()
	l, err := Open(":memory:")
	must(t, err)
	t.Cleanup(func() { l.Close() })
	return l
}

func sendIDs(sends []Send) []string {
	ids := make([]string, 0, len(sends))
	for _, s := range sends {
		ids = append(ids, s.SendID)
	}
	return ids
}
