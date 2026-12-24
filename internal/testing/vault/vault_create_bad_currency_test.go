package vault_test

import (
	"bytes"
	"strings"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func TestVaultCreateBadCurrencyFromBinary(t *testing.T) {
	badCurrency, placeholder := keylet.BadCurrency(), keylet.CurrencyBytes("USD")
	tooLong := strings.Repeat("AA", vault.MaxVaultDataLength+1)
	for _, tc := range []struct {
		name string
		fix  bool
		data string
		want string
	}{
		{name: "without fix", want: jtx.TesSUCCESS},
		{name: "without fix and oversized data", data: tooLong, want: jtx.TemMALFORMED},
		{name: "with fix", fix: true, want: jtx.TemBAD_CURRENCY},
		{name: "with fix and oversized data", fix: true, data: tooLong, want: jtx.TemBAD_CURRENCY},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newVaultEnvWith(t, map[string]bool{"fixLendingProtocolV1_2": tc.fix})
			issuer, owner := jtx.NewAccount("issuer"), jtx.NewAccount("owner")
			env.Fund(issuer, owner)
			env.Close()

			vaultKey := keylet.Vault(owner.AccountID(), env.Seq(owner))
			create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "USD", Issuer: issuer.Address})
			create.Common.Fee = createFee
			create.Data = tc.data
			sequence := env.Seq(owner)
			create.Common.Sequence = &sequence
			blob, err := tx.SerializeTransaction(create)
			require.NoError(t, err)
			require.Equal(t, 1, bytes.Count(blob, placeholder[:]))
			parsed, err := tx.ParseFromBinary(bytes.Replace(blob, placeholder[:], badCurrency[:], 1))
			require.NoError(t, err)

			require.Equal(t, tc.want, env.Submit(parsed).Code)
			require.Equal(t, tc.want == jtx.TesSUCCESS, env.LedgerEntryExists(vaultKey))
			if tc.want == jtx.TesSUCCESS {
				info, err := vault.ReadVaultInfo(env.Ledger(), vaultKey)
				require.NoError(t, err)
				require.Equal(t, badCurrency, keylet.CurrencyBytes(info.Asset.Currency))
			}
		})
	}
}
