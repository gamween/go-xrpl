package applystate

import (
	"errors"
	"slices"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	ledgercore "github.com/LeJamon/go-xrpl/internal/ledger"
	"github.com/LeJamon/go-xrpl/internal/tx"
)

func TestPersistentKeysFollowTheStagedTable(t *testing.T) {
	errStaged := errors.New("staged work failed")

	for _, tc := range []struct {
		name string
		err  error
		want [][32]byte
	}{
		{name: "committed", want: [][32]byte{{1}, {3}}},
		{name: "rolled back", err: errStaged, want: [][32]byte{{3}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := NewApplyStateTable(newRecordingBaseView(), [32]byte{2}, 3, amendment.AllSupportedRules())
			table.MarkPersistent([32]byte{3})

			err := table.ApplyAtomically(func(staged ledgercore.Writer) error {
				staged.(*ApplyStateTable).MarkPersistent([32]byte{1})
				return tc.err
			})
			if !errors.Is(err, tc.err) {
				t.Fatalf("ApplyAtomically error: got %v, want %v", err, tc.err)
			}
			if got := table.PersistentKeys(); !slices.Equal(got, tc.want) {
				t.Fatalf("persistent keys: got %x, want %x", got, tc.want)
			}
		})
	}
}

func TestPersistentKeysAreNotLedgerChanges(t *testing.T) {
	base := newRecordingBaseView()
	table := NewApplyStateTable(base, [32]byte{2}, 3, amendment.AllSupportedRules())
	tx.MarkPersistent(table, [32]byte{1})

	metadata, err := table.Apply()
	if err != nil {
		t.Fatalf("apply table: %v", err)
	}
	if len(metadata.AffectedNodes) != 0 {
		t.Fatalf("affected nodes: got %d, want 0", len(metadata.AffectedNodes))
	}
	if base.attempts != 0 {
		t.Fatalf("base mutations: got %d, want 0", base.attempts)
	}
}
