package vault_test

import (
	"encoding/hex"
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	credentialtest "github.com/LeJamon/go-xrpl/internal/testing/credential"
	permissioneddomaintest "github.com/LeJamon/go-xrpl/internal/testing/permissioneddomain"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

type firstDepositFixture struct {
	t        *testing.T
	env      *jtx.TestEnv
	alice    *jtx.Account
	issuer   *jtx.Account
	vaultKey keylet.Keylet
	tokenKey keylet.Keylet
}

func newFirstDepositFixture(t *testing.T, version uint8, private, fix bool) *firstDepositFixture {
	t.Helper()
	create := map[string]bool{
		"fixCleanup3_4_0":        true,
		"LendingProtocolV1_1":    version != 0,
		"fixLendingProtocolV1_2": version == vault.VaultVersionFixedPrecision,
	}
	f := &firstDepositFixture{
		t: t, env: newVaultEnvWith(t, create),
		alice: jtx.NewAccount("alice"), issuer: jtx.NewAccount("credential-issuer"),
	}
	owner := jtx.NewAccount("owner")
	for _, account := range []*jtx.Account{owner, f.alice, f.issuer} {
		f.env.FundAmount(account, 100_000_000_000)
	}

	f.vaultKey = keylet.Vault(owner.AccountID(), f.env.Seq(owner))
	vaultCreate := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "XRP"})
	vaultCreate.Common.Fee = createFee
	if private {
		domainKey := keylet.PermissionedDomain(f.issuer.AccountID(), f.env.Seq(f.issuer))
		domain := permissioneddomaintest.DomainSet(f.issuer)
		for _, credentialType := range []string{"credential", "expiring"} {
			domain.Credential(f.issuer, hex.EncodeToString([]byte(credentialType)))
		}
		jtx.RequireTxSuccess(t, f.env.Submit(domain.Build()))
		f.acceptCredential("credential", 0)
		vaultCreate.SetFlags(vault.VaultFlagPrivate)
		vaultCreate.DomainID = vaultIDFromKey(domainKey)
	}
	jtx.RequireTxSuccess(t, f.env.Submit(vaultCreate))
	requireVaultVersion(t, f.env, f.vaultKey, version)
	setAmendments(f.env, map[string]bool{"fixLendingProtocolV1_2": fix})
	info, err := vault.ReadVaultInfo(f.env.Ledger(), f.vaultKey)
	require.NoError(t, err)
	f.tokenKey = keylet.MPTokenByID(info.ShareMPTID, f.alice.AccountID())
	return f
}

func (f *firstDepositFixture) acceptCredential(credentialType string, expiration uint32) keylet.Keylet {
	f.t.Helper()
	create := credentialtest.CredentialCreateText(f.issuer, f.alice, credentialType)
	if expiration != 0 {
		create.Expiration(expiration)
	}
	jtx.RequireTxSuccess(f.t, f.env.Submit(create.Build()))
	jtx.RequireTxSuccess(f.t, f.env.Submit(credentialtest.CredentialAcceptText(f.alice, f.issuer, credentialType).Build()))
	return keylet.Credential(f.alice.AccountID(), f.issuer.AccountID(), []byte(credentialType))
}

func (f *firstDepositFixture) reserve(owners uint32) uint64 {
	return f.env.ReserveBase() + uint64(owners)*f.env.ReserveIncrement()
}

func (f *firstDepositFixture) requireDeposit(want string, amount, ticket uint64, owners uint32) {
	f.t.Helper()
	balance := f.env.Balance(f.alice)
	deposit := vault.NewVaultDeposit(f.alice.Address, vaultIDFromKey(f.vaultKey), tx.NewXRPAmount(int64(amount)))
	if ticket != 0 {
		jtx.WithTicketSeq(deposit, uint32(ticket))
	}
	require.Equal(f.t, want, f.env.Submit(deposit).Code)
	paid := f.env.BaseFee()
	if want == jtx.TesSUCCESS {
		paid += amount
	}
	require.Equal(f.t, balance-paid, f.env.Balance(f.alice))
	require.Equal(f.t, owners, f.env.OwnerCount(f.alice))
	require.Equal(f.t, want == jtx.TesSUCCESS, f.env.LedgerEntryExists(f.tokenKey))
}

func TestFirstXRPDepositLeavesShareReserve(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version uint8
		private bool
	}{
		{name: "FixedPrecision", version: vault.VaultVersionFixedPrecision},
		{name: "CashBasis", version: vault.VaultVersionCashBasis},
		{name: "without LEVersion"},
		{name: "private FixedPrecision", version: vault.VaultVersionFixedPrecision, private: true},
	} {
		t.Run(tc.name+" without fix", func(t *testing.T) {
			f := newFirstDepositFixture(t, tc.version, tc.private, false)
			owners := f.env.OwnerCount(f.alice)
			f.requireDeposit(jtx.TesSUCCESS, f.env.Balance(f.alice)-f.reserve(owners)-f.env.BaseFee(), 0, owners+1)
			require.Equal(t, f.reserve(owners), f.env.Balance(f.alice))
		})
		t.Run(tc.name+" with fix", func(t *testing.T) {
			f := newFirstDepositFixture(t, tc.version, tc.private, true)
			owners := f.env.OwnerCount(f.alice)
			f.requireDeposit(jtx.TecINSUFFICIENT_RESERVE, f.env.Balance(f.alice)-f.reserve(owners)-f.env.BaseFee(), 0, owners)
			f.requireDeposit(jtx.TecINSUFFICIENT_RESERVE, f.env.Balance(f.alice)-f.reserve(owners+1)+1, 0, owners)
			f.requireDeposit(jtx.TesSUCCESS, f.env.Balance(f.alice)-f.reserve(owners+1), 0, owners+1)
		})
	}
}

func TestFirstXRPDepositCountsDeletedObjects(t *testing.T) {
	for _, fix := range []bool{false, true} {
		t.Run(fmt.Sprintf("Ticket fix=%t", fix), func(t *testing.T) {
			f := newFirstDepositFixture(t, vault.VaultVersionFixedPrecision, false, fix)
			ticket := uint64(f.env.CreateTickets(f.alice, 2))
			owners := f.env.OwnerCount(f.alice)
			f.requireDeposit(jtx.TecINSUFFICIENT_FUNDS, f.env.Balance(f.alice)-f.reserve(owners)+1, ticket, owners-1)
			f.requireDeposit(jtx.TesSUCCESS, f.env.Balance(f.alice)-f.reserve(owners-1), ticket+1, owners-1)
		})
		t.Run(fmt.Sprintf("expired credential fix=%t", fix), func(t *testing.T) {
			f := newFirstDepositFixture(t, vault.VaultVersionFixedPrecision, true, fix)
			expiration := f.env.NowRipple() + 100
			expired := f.acceptCredential("expiring", expiration)
			f.env.CloseToParentCloseTime(expiration + 1)
			owners := f.env.OwnerCount(f.alice)
			f.requireDeposit(jtx.TecINSUFFICIENT_FUNDS, f.env.Balance(f.alice)-f.reserve(owners)+1, 0, owners)
			require.True(t, f.env.LedgerEntryExists(expired))
			f.requireDeposit(jtx.TesSUCCESS, f.env.Balance(f.alice)-f.reserve(owners), 0, owners)
			require.False(t, f.env.LedgerEntryExists(expired))
		})
	}
}
