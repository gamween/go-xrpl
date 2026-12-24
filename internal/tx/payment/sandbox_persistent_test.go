package payment

import (
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/tx/applystate"
	"github.com/stretchr/testify/require"
)

func TestPersistentKeysFollowTheAppliedSandboxes(t *testing.T) {
	key := [32]byte{7}

	for _, tc := range []struct {
		name string
		mark func(t *testing.T, table *applystate.ApplyStateTable)
		want [][32]byte
	}{
		{
			name: "discarded sandbox",
			mark: func(_ *testing.T, table *applystate.ApplyStateTable) {
				NewPaymentSandbox(table).MarkPersistent(key)
			},
			want: [][32]byte{},
		},
		{
			name: "applied sandbox",
			mark: func(t *testing.T, table *applystate.ApplyStateTable) {
				sandbox := NewPaymentSandbox(table)
				sandbox.MarkPersistent(key)
				require.NoError(t, sandbox.ApplyToView(table))
			},
			want: [][32]byte{key},
		},
		{
			name: "child applied to its parent",
			mark: func(t *testing.T, table *applystate.ApplyStateTable) {
				outer := NewPaymentSandbox(table)
				inner := NewChildSandbox(outer)
				inner.MarkPersistent(key)
				require.NoError(t, inner.Apply(outer))
				require.NoError(t, outer.ApplyToView(table))
			},
			want: [][32]byte{key},
		},
		{
			name: "root sandbox applied to another root sandbox",
			mark: func(t *testing.T, table *applystate.ApplyStateTable) {
				outer := NewPaymentSandbox(table)
				inner := NewPaymentSandbox(outer)
				inner.MarkPersistent(key)
				require.NoError(t, inner.ApplyToView(outer))
				require.NoError(t, outer.ApplyToView(table))
			},
			want: [][32]byte{key},
		},
		{
			name: "child discarded under an applied parent",
			mark: func(t *testing.T, table *applystate.ApplyStateTable) {
				outer := NewPaymentSandbox(table)
				NewChildSandbox(outer).MarkPersistent(key)
				require.NoError(t, outer.ApplyToView(table))
			},
			want: [][32]byte{},
		},
		{
			name: "sandbox reset before it is applied",
			mark: func(t *testing.T, table *applystate.ApplyStateTable) {
				sandbox := NewPaymentSandbox(table)
				sandbox.MarkPersistent(key)
				sandbox.Reset()
				require.NoError(t, sandbox.ApplyToView(table))
			},
			want: [][32]byte{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := NewPaymentSandbox(newPaymentMockLedgerView())
			table := applystate.NewApplyStateTable(base, [32]byte{1}, 2, amendment.AllSupportedRules())
			tc.mark(t, table)
			require.Equal(t, tc.want, table.PersistentKeys())
		})
	}
}
