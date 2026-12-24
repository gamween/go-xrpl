package lending_test

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/credential"
	"github.com/LeJamon/go-xrpl/internal/testing/depositpreauth"
	mpttest "github.com/LeJamon/go-xrpl/internal/testing/mpt"
	"github.com/LeJamon/go-xrpl/internal/testing/permissioneddomain"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

const payoutUnit = 10

type payoutOptions struct {
	transferFee   bool
	requireAuth   bool
	issuerSubmits bool
}

type payoutRequest struct {
	destination string
	amount      tx.Amount
	credentials []string
	tag         *uint32
}

type payoutFixture struct {
	t                             *testing.T
	env                           *jtx.TestEnv
	issuer, submitter, dest, cred *jtx.Account
	token                         *mpttest.MPTTester
	asset                         tx.Asset
	vaultKey                      keylet.Keylet
	brokerKey                     keylet.Keylet
	cover                         bool
}

func newPayoutFixture(t *testing.T, kind string, cover, fix bool, opts payoutOptions) *payoutFixture {
	t.Helper()
	env := newLendingEnv(t)
	for _, name := range []string{"Credentials", "fixCleanup3_4_0", "fixCleanup3_5_0"} {
		env.EnableFeature(name)
	}
	if !cover {
		env.EnableFeature("LendingProtocolV1_1")
	}
	setLendingV12(env, fix)
	f := &payoutFixture{
		t: t, env: env, cover: cover,
		issuer:    jtx.NewAccount("payout-issuer"),
		submitter: jtx.NewAccount("payout-submitter"),
		dest:      jtx.NewAccount("payout-dest"),
		cred:      jtx.NewAccount("payout-credential-issuer"),
	}
	for _, account := range []*jtx.Account{f.issuer, f.submitter, f.dest, f.cred} {
		env.FundAmount(account, 100_000_000_000)
	}
	f.issueAsset(kind, opts)
	if opts.issuerSubmits {
		f.submitter = f.issuer
	}

	f.vaultKey = keylet.Vault(f.submitter.AccountID(), env.Seq(f.submitter))
	create := vault.NewVaultCreate(f.submitter.Address, f.asset)
	create.Common.Fee = reserveIncrement
	jtx.RequireTxSuccess(t, env.Submit(create))
	version := vault.VaultVersionCashBasis
	if fix {
		version = vault.VaultVersionFixedPrecision
	}
	if !cover {
		require.EqualValues(t, version, decodeLendingEntry(t, env, f.vaultKey)["LEVersion"])
	}
	jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(f.submitter.Address, keyHex(f.vaultKey), f.amount(1000))))
	if cover {
		f.brokerKey = keylet.LoanBroker(f.submitter.AccountID(), env.Seq(f.submitter))
		jtx.RequireTxSuccess(t, env.Submit(lending.NewLoanBrokerSet(f.submitter.Address, keyHex(f.vaultKey))))
		jtx.RequireTxSuccess(t, env.Submit(lending.NewLoanBrokerCoverDeposit(f.submitter.Address, keyHex(f.brokerKey), f.amount(1000))))
	}
	return f
}

func keyHex(key keylet.Keylet) string {
	return strings.ToUpper(hex.EncodeToString(key.Key[:]))
}

func (f *payoutFixture) issueAsset(kind string, opts payoutOptions) {
	f.t.Helper()
	holders := []*jtx.Account{f.submitter, f.dest}
	switch kind {
	case "XRP":
		f.asset = tx.Asset{Currency: "XRP"}
	case "IOU":
		if opts.requireAuth {
			f.env.EnableRequireAuth(f.issuer)
		}
		if opts.transferFee {
			f.env.SetTransferRate(f.issuer, 1_250_000_000)
		}
		f.asset = tx.Asset{Currency: "USD", Issuer: f.issuer.Address}
		for _, holder := range holders {
			f.env.Trust(holder, f.amount(1_000_000))
			if opts.requireAuth {
				f.env.AuthorizeTrustLine(f.issuer, holder, "USD")
			}
		}
		f.env.PayIOU(f.issuer, f.submitter, f.issuer, "USD", 10_000)
	case "MPT":
		create := mpttest.CreateOpts{Flags: mpttest.TfMPTCanTransfer | mpttest.TfMPTCanLock}
		if opts.requireAuth {
			create.Flags |= mpttest.TfMPTRequireAuth
		}
		if opts.transferFee {
			create.TransferFee = mpttest.PtrUint16(25_000)
		}
		f.token = mpttest.NewMPTTester(f.t, f.env, f.issuer, mpttest.MPTInit{Holders: holders})
		f.token.Create(create)
		for _, holder := range holders {
			f.token.Authorize(mpttest.AuthorizeOpts{Account: holder})
			if opts.requireAuth {
				f.token.Authorize(mpttest.AuthorizeOpts{Holder: holder})
			}
		}
		f.token.Pay(f.issuer, f.submitter, 10_000)
		f.asset = tx.Asset{MPTIssuanceID: f.token.IssuanceID()}
	}
}

func (f *payoutFixture) amount(value int64) tx.Amount {
	switch {
	case f.token != nil:
		return f.token.MPTAmount(value)
	case f.asset.IsNative():
		return tx.NewXRPAmount(value * 1_000_000)
	default:
		return tx.NewIssuedAmountFromFloat64(float64(value), "USD", f.issuer.Address)
	}
}

func (f *payoutFixture) submit(request payoutRequest) string {
	f.t.Helper()
	if f.cover {
		w := lending.NewLoanBrokerCoverWithdraw(f.submitter.Address, keyHex(f.brokerKey), request.amount)
		w.Destination, w.CredentialIDs, w.DestinationTag = request.destination, request.credentials, request.tag
		return f.env.Submit(w).Code
	}
	w := vault.NewVaultWithdraw(f.submitter.Address, keyHex(f.vaultKey), request.amount)
	w.Destination, w.CredentialIDs, w.DestinationTag = request.destination, request.credentials, request.tag
	return f.env.Submit(w).Code
}

func (f *payoutFixture) payoutTo(destination string) string {
	f.t.Helper()
	return f.submit(payoutRequest{destination: destination, amount: f.amount(payoutUnit)})
}

func (f *payoutFixture) source() float64 {
	f.t.Helper()
	key, field := f.vaultKey, "AssetsTotal"
	if f.cover {
		key, field = f.brokerKey, "CoverAvailable"
	}
	value, err := strconv.ParseFloat(fmt.Sprint(decodeLendingEntry(f.t, f.env, key)[field]), 64)
	require.NoError(f.t, err)
	if f.asset.IsNative() {
		value /= 1_000_000
	}
	return value
}

func (f *payoutFixture) held(account *jtx.Account) float64 {
	f.t.Helper()
	switch {
	case f.token != nil:
		data, err := f.env.LedgerEntry(f.mptokenKey(account))
		require.NoError(f.t, err)
		holding, err := state.ParseMPToken(data)
		require.NoError(f.t, err)
		return float64(holding.MPTAmount)
	case f.asset.IsNative():
		return float64(f.env.Balance(account) / 1_000_000)
	default:
		return f.env.BalanceIOU(account, "USD", f.issuer)
	}
}

func (f *payoutFixture) mptokenKey(account *jtx.Account) keylet.Keylet {
	f.t.Helper()
	raw, err := hex.DecodeString(f.token.IssuanceID())
	require.NoError(f.t, err)
	return keylet.MPTokenByID([24]byte(raw), account.AccountID())
}

func (f *payoutFixture) requireIssuerReturn() {
	f.t.Helper()
	before := f.source()
	require.Equal(f.t, jtx.TesSUCCESS, f.payoutTo(f.issuer.Address))
	require.Equal(f.t, before-payoutUnit, f.source())
}

func (f *payoutFixture) requirePayoutToDest(want string, tag *uint32, credentials ...string) {
	f.t.Helper()
	source, held := f.source(), f.held(f.dest)
	require.Equal(f.t, want, f.submit(payoutRequest{
		destination: f.dest.Address, amount: f.amount(payoutUnit), credentials: credentials, tag: tag,
	}))
	paid := 0.0
	if want == jtx.TesSUCCESS {
		paid = payoutUnit
	}
	require.Equal(f.t, source-paid, f.source())
	require.Equal(f.t, held+paid, f.held(f.dest))
}

func (f *payoutFixture) acceptCredential(credentialType string, expiration uint32) keylet.Keylet {
	f.t.Helper()
	create := credential.CredentialCreateText(f.cred, f.submitter, credentialType)
	if expiration != 0 {
		create.Expiration(expiration)
	}
	jtx.RequireTxSuccess(f.t, f.env.Submit(create.Build()))
	jtx.RequireTxSuccess(f.t, f.env.Submit(credential.CredentialAcceptText(f.submitter, f.cred, credentialType).Build()))
	return keylet.Credential(f.submitter.AccountID(), f.cred.AccountID(), []byte(credentialType))
}

func forEachPayout(t *testing.T, kinds []string, fixes []bool, run func(t *testing.T, kind string, cover, fix bool)) {
	t.Helper()
	for _, kind := range kinds {
		for _, cover := range []bool{false, true} {
			for _, fix := range fixes {
				t.Run(fmt.Sprintf("%s cover=%t fix=%t", kind, cover, fix), func(t *testing.T) {
					run(t, kind, cover, fix)
				})
			}
		}
	}
}

func thirdPartyResult(fix bool, withoutFix string) string {
	if fix {
		return jtx.TecNO_PERMISSION
	}
	return withoutFix
}

func TestWithdrawalToThirdPartyIsRefused(t *testing.T) {
	forEachPayout(t, []string{"XRP", "IOU", "MPT"}, []bool{false, true}, func(t *testing.T, kind string, cover, fix bool) {
		f := newPayoutFixture(t, kind, cover, fix, payoutOptions{})
		credKey := f.acceptCredential("welcome", 0)
		f.env.EnableDepositAuth(f.dest)
		f.env.EnableRequireDest(f.dest)
		jtx.RequireTxSuccess(t, f.env.Submit(depositpreauth.Auth(f.dest, f.submitter).Build()))
		jtx.RequireTxSuccess(t, f.env.Submit(depositpreauth.AuthCredentials(f.dest, []depositpreauth.AuthorizeCredentials{
			depositpreauth.AuthorizeCredentialText(f.cred, "welcome"),
		}).Build()))

		tag := mpttest.PtrUint32(7)
		f.requirePayoutToDest(thirdPartyResult(fix, "tecDST_TAG_NEEDED"), nil)
		f.requirePayoutToDest(thirdPartyResult(fix, jtx.TesSUCCESS), tag)
		f.requirePayoutToDest(thirdPartyResult(fix, jtx.TesSUCCESS), tag, keyHex(credKey))
	})
}

func TestWithdrawalIsRefusedBeforeDestinationChecks(t *testing.T) {
	forEachPayout(t, []string{"XRP", "IOU", "MPT"}, []bool{true}, func(t *testing.T, kind string, cover, fix bool) {
		f := newPayoutFixture(t, kind, cover, fix, payoutOptions{})
		stranger := jtx.NewAccount("payout-stranger")
		f.env.Fund(stranger)
		pseudo, ok := decodeLendingEntry(t, f.env, f.vaultKey)["Account"].(string)
		require.True(t, ok)
		pseudoWant := jtx.TecNO_PERMISSION
		if cover {
			pseudoWant = "tecPSEUDO_ACCOUNT"
		}

		before := f.source()
		require.Equal(t, jtx.TecNO_PERMISSION, f.payoutTo(jtx.NewAccount("payout-missing").Address))
		require.Equal(t, jtx.TecNO_PERMISSION, f.payoutTo(stranger.Address))
		require.Equal(t, pseudoWant, f.payoutTo(pseudo))
		require.Equal(t, before, f.source())
	})
}

func TestRefusedWithdrawalKeepsExpiredCredential(t *testing.T) {
	forEachPayout(t, []string{"XRP", "IOU", "MPT"}, []bool{false, true}, func(t *testing.T, kind string, cover, fix bool) {
		f := newPayoutFixture(t, kind, cover, fix, payoutOptions{})
		expiration := f.env.NowRipple() + 100
		credKey := f.acceptCredential("expiring", expiration)
		f.env.CloseToParentCloseTime(expiration + 100)

		f.requirePayoutToDest(thirdPartyResult(fix, jtx.TecEXPIRED), nil, keyHex(credKey))
		require.Equal(t, fix, f.env.LedgerEntryExists(credKey))
	})
}

func TestIssuerWithdrawsOnlyToItself(t *testing.T) {
	forEachPayout(t, []string{"IOU", "MPT"}, []bool{false, true}, func(t *testing.T, kind string, cover, fix bool) {
		f := newPayoutFixture(t, kind, cover, fix, payoutOptions{transferFee: true, issuerSubmits: true})
		f.requirePayoutToDest(thirdPartyResult(fix, jtx.TesSUCCESS), nil)
		before := f.source()
		require.Equal(t, jtx.TesSUCCESS, f.payoutTo(""))
		require.Equal(t, before-payoutUnit, f.source())
	})
}

func TestWithdrawalToIssuerWhileFrozen(t *testing.T) {
	forEachPayout(t, []string{"IOU", "MPT"}, []bool{false, true}, func(t *testing.T, kind string, cover, fix bool) {
		f := newPayoutFixture(t, kind, cover, fix, payoutOptions{transferFee: true})
		f.requireIssuerReturn()

		frozen := jtx.TecFROZEN
		if f.token != nil {
			frozen = jtx.TecLOCKED
			f.token.Set(mpttest.SetOpts{Holder: f.submitter, Flags: mpttest.TfMPTLock})
		} else {
			f.env.FreezeTrustLine(f.issuer, f.submitter, "USD")
		}
		f.requireIssuerReturn()
		f.requirePayoutToDest(thirdPartyResult(fix, frozen), nil)
	})
}

func TestWithdrawalToSelfPaysNoTransferFee(t *testing.T) {
	forEachPayout(t, []string{"XRP", "IOU", "MPT"}, []bool{true}, func(t *testing.T, kind string, cover, fix bool) {
		f := newPayoutFixture(t, kind, cover, fix, payoutOptions{transferFee: true})
		for _, destination := range []string{"", f.submitter.Address} {
			source, held := f.source(), f.held(f.submitter)
			require.Equal(t, jtx.TesSUCCESS, f.payoutTo(destination))
			require.Equal(t, source-payoutUnit, f.source())
			require.InDelta(t, held+payoutUnit, f.held(f.submitter), 1)
		}
	})
}

func TestWithdrawalBySubmitterThatCannotHoldAsset(t *testing.T) {
	for _, tc := range []struct {
		name         string
		kind         string
		requireAuth  bool
		unauthorized bool
	}{
		{name: "unauthorized MPToken", kind: "MPT", requireAuth: true, unauthorized: true},
		{name: "no MPToken", kind: "MPT"},
		{name: "no trust line", kind: "IOU"},
		{name: "no trust line with RequireAuth", kind: "IOU", requireAuth: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forEachPayout(t, []string{tc.kind}, []bool{false, true}, func(t *testing.T, kind string, cover, fix bool) {
				f := newPayoutFixture(t, kind, cover, fix, payoutOptions{requireAuth: tc.requireAuth})
				rest := f.held(f.submitter)
				switch {
				case tc.unauthorized:
					f.token.Authorize(mpttest.AuthorizeOpts{Holder: f.submitter, Flags: mpttest.TfMPTUnauthorize})
					require.Equal(t, jtx.TecNO_AUTH, f.payoutTo(""))
				case kind == "MPT":
					f.token.Pay(f.submitter, f.issuer, int64(rest))
					f.token.Authorize(mpttest.AuthorizeOpts{Account: f.submitter, Flags: mpttest.TfMPTUnauthorize})
					require.False(t, f.env.LedgerEntryExists(f.mptokenKey(f.submitter)))
				default:
					f.env.PayIOU(f.submitter, f.issuer, f.issuer, "USD", rest)
					f.env.Trust(f.submitter, f.amount(0))
					require.False(t, f.env.TrustLineExists(f.submitter, f.issuer, "USD"))
				}

				want := thirdPartyResult(fix, jtx.TesSUCCESS)
				f.requirePayoutToDest(want, nil)
				if !cover {
					shareID, ok := decodeLendingEntry(t, f.env, f.vaultKey)["ShareMPTID"].(string)
					require.True(t, ok)
					require.Equal(t, want, f.submit(payoutRequest{
						destination: f.dest.Address, amount: state.NewMPTAmountWithIssuanceID(payoutUnit, "", shareID),
					}))
				}
				f.requireIssuerReturn()
			})
		})
	}
}

func TestPrivateVaultWithdrawAfterLosingAccess(t *testing.T) {
	const credentialType = "member"
	for _, loss := range []string{"credential deleted", "credential expired", "domain deleted"} {
		t.Run(loss, func(t *testing.T) {
			f := newPayoutFixture(t, "IOU", false, true, payoutOptions{})
			env := f.env
			domainKey := keylet.PermissionedDomain(f.cred.AccountID(), env.Seq(f.cred))
			jtx.RequireTxSuccess(t, env.Submit(permissioneddomain.DomainSet(f.cred).
				Credential(f.cred, hex.EncodeToString([]byte(credentialType))).Build()))
			expiration := uint32(0)
			if loss == "credential expired" {
				expiration = env.NowRipple() + 1000
			}
			f.acceptCredential(credentialType, expiration)
			jtx.RequireTxSuccess(t, env.Submit(credential.CredentialCreateText(f.cred, f.dest, credentialType).Build()))
			jtx.RequireTxSuccess(t, env.Submit(credential.CredentialAcceptText(f.dest, f.cred, credentialType).Build()))

			owner := jtx.NewAccount("payout-vault-owner")
			env.FundAmount(owner, 100_000_000_000)
			f.vaultKey = keylet.Vault(owner.AccountID(), env.Seq(owner))
			create := vault.NewVaultCreate(owner.Address, f.asset)
			create.Common.Fee = reserveIncrement
			create.SetFlags(vault.VaultFlagPrivate)
			create.DomainID = keyHex(domainKey)
			jtx.RequireTxSuccess(t, env.Submit(create))
			jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(f.submitter.Address, keyHex(f.vaultKey), f.amount(1000))))

			switch loss {
			case "credential deleted":
				jtx.RequireTxSuccess(t, env.Submit(credential.CredentialDeleteText(f.cred, f.submitter, f.cred, credentialType).Build()))
			case "credential expired":
				env.CloseToParentCloseTime(expiration + 1)
			default:
				jtx.RequireTxSuccess(t, env.Submit(permissioneddomain.DomainDelete(f.cred, keyHex(domainKey)).Build()))
			}

			f.requirePayoutToDest(jtx.TecNO_PERMISSION, nil)
			before := f.source()
			require.Equal(t, jtx.TesSUCCESS, f.payoutTo(""))
			require.Equal(t, before-payoutUnit, f.source())
			f.requireIssuerReturn()
		})
	}
}
