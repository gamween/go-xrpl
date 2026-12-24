package lending_test

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/accountset"
	mpttest "github.com/LeJamon/go-xrpl/internal/testing/mpt"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	txsign "github.com/LeJamon/go-xrpl/internal/tx/sign"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

type iouBrokerOptions struct {
	scale           uint8
	funds           float64
	deposit         float64
	cover           float64
	coverRate       uint32
	liquidationRate uint32
}

func newIOUBroker(t *testing.T, env *jtx.TestEnv, opts iouBrokerOptions) *loanSetAssetFixture {
	t.Helper()
	f := &loanSetAssetFixture{
		env:      env,
		issuer:   jtx.NewAccount("iou-issuer"),
		owner:    jtx.NewAccount("iou-owner"),
		borrower: jtx.NewAccount("iou-borrower"),
	}
	for _, account := range []*jtx.Account{f.issuer, f.owner, f.borrower} {
		env.FundAmount(account, 10_000_000_000)
	}
	jtx.RequireTxSuccess(t, env.Submit(accountset.AccountSet(f.issuer).AllowClawback().Build()))
	f.asset = tx.Asset{Currency: "USD", Issuer: f.issuer.Address}
	for _, account := range []*jtx.Account{f.owner, f.borrower} {
		env.Trust(account, f.iou(opts.funds*2))
		env.PayIOU(f.issuer, account, f.issuer, "USD", opts.funds)
	}

	f.vaultKey = keylet.Vault(f.owner.AccountID(), env.Seq(f.owner))
	f.vaultID = strings.ToUpper(hex.EncodeToString(f.vaultKey.Key[:]))
	create := vault.NewVaultCreate(f.owner.Address, f.asset)
	create.Common.Fee = reserveIncrement
	kind, subscription := vault.VaultKindClosedEnded, env.NowRipple()+60
	redemption := subscription + 365*24*3600
	create.VaultKind, create.SubscriptionDate, create.RedemptionDate = &kind, &subscription, &redemption
	create.Scale = &opts.scale
	jtx.RequireTxSuccess(t, env.Submit(create))
	jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(f.owner.Address, f.vaultID, f.iou(opts.deposit))))
	env.CloseToParentCloseTime(subscription + 1)

	f.brokerKey = keylet.LoanBroker(f.owner.AccountID(), env.Seq(f.owner)).Key
	f.brokerID = strings.ToUpper(hex.EncodeToString(f.brokerKey[:]))
	broker := lending.NewLoanBrokerSet(f.owner.Address, f.vaultID)
	broker.CoverRateMinimum, broker.CoverRateLiquidation = &opts.coverRate, &opts.liquidationRate
	jtx.RequireTxSuccess(t, env.Submit(broker))
	jtx.RequireTxSuccess(t, env.Submit(lending.NewLoanBrokerCoverDeposit(f.owner.Address, f.brokerID, f.iou(opts.cover))))
	return f
}

func (f *loanSetAssetFixture) iou(value float64) tx.Amount {
	return tx.NewIssuedAmountFromFloat64(value, "USD", f.issuer.Address)
}

func submitConfiguredLoanSet(t *testing.T, f *loanSetAssetFixture, principal string, configure func(*lending.LoanSet)) jtx.TxResult {
	t.Helper()
	loan := lending.NewLoanSet(f.borrower.Address, f.brokerID, principal)
	loan.Counterparty = f.owner.Address
	loan.Fee = "20"
	loan.SigningPubKey = strings.ToUpper(f.borrower.PublicKeyHex())
	configure(loan)
	signature, err := txsign.SignCounterpartyWithRules(
		loan,
		strings.ToUpper(f.owner.PublicKeyHex()),
		"00"+strings.ToUpper(f.owner.PrivateKeyHex()),
		f.env.Rules(),
	)
	require.NoError(t, err)
	loan.CounterpartySignature = signature
	return f.env.Submit(loan)
}

func requireLoanSet(t *testing.T, f *loanSetAssetFixture, sequence uint32, principal, serviceFee string, payments, interval uint32) keylet.Keylet {
	t.Helper()
	jtx.RequireTxSuccess(t, submitConfiguredLoanSet(t, f, principal, func(loan *lending.LoanSet) {
		loan.PaymentTotal, loan.PaymentInterval = &payments, &interval
		if serviceFee != "" {
			loan.LoanServiceFee = &serviceFee
		}
	}))
	return keylet.Loan(f.brokerKey, sequence)
}

func submitLoanPay(f *loanSetAssetFixture, loanKey keylet.Keylet, amount tx.Amount, flags uint32) jtx.TxResult {
	payment := lending.NewLoanPay(f.borrower.Address, hex.EncodeToString(loanKey.Key[:]), amount)
	payment.SetFlags(flags)
	return f.env.Submit(payment)
}

func newFrozenPayeeLoan(t *testing.T, kind string, fix bool, serviceFee string) (*loanSetAssetFixture, keylet.Keylet, string) {
	t.Helper()
	var flags []uint32
	if kind == "MPT" {
		flags = append(flags, mpttest.TfMPTCanLock)
	}
	f := newLoanSetAssetFixtureWithEnv(t, newLendingV12Env(t, fix), kind, true, flags...)
	f.createHolding(f.owner)
	loanKey := requireLoanSet(t, f, 1, "1200", serviceFee, 12, 1000)

	pseudoID := loanBrokerPseudoAccount(t, f)
	if kind == "IOU" {
		deepFreezeLoanSetTrustLine(t, f, f.owner.AccountID())
		deepFreezeLoanSetTrustLine(t, f, pseudoID)
		return f, loanKey, jtx.TecFROZEN
	}
	pseudo := jtx.NewAccountWithAddress("broker-pseudo", state.EncodeAccountIDSafe(pseudoID))
	for _, holder := range []*jtx.Account{f.owner, pseudo} {
		f.token.Set(mpttest.SetOpts{Holder: holder, Flags: mpttest.TfMPTLock})
	}
	return f, loanKey, jtx.TecLOCKED
}

func TestLoanPayFrozenBrokerPseudoAccount(t *testing.T) {
	for _, kind := range []string{"IOU", "MPT"} {
		for _, serviceFee := range []string{"", "10"} {
			for _, fix := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s service fee %q fix=%t", kind, serviceFee, fix), func(t *testing.T) {
					f, loanKey, frozen := newFrozenPayeeLoan(t, kind, fix, serviceFee)
					brokerKey := keylet.LoanBrokerByID(f.brokerKey)
					broker := decodeLendingEntry(t, f.env, brokerKey)
					available := decodeLendingEntry(t, f.env, f.vaultKey)["AssetsAvailable"]

					result := submitLoanPay(f, loanKey, f.amount(110), 0)
					remaining := decodeLendingEntry(t, f.env, loanKey)["PaymentRemaining"]
					if serviceFee != "" || !fix {
						jtx.RequireTxClaimed(t, result, frozen)
						require.EqualValues(t, 12, remaining)
						require.Equal(t, available, decodeLendingEntry(t, f.env, f.vaultKey)["AssetsAvailable"])
						require.Equal(t, broker, decodeLendingEntry(t, f.env, brokerKey))
						return
					}
					jtx.RequireTxSuccess(t, result)
					require.EqualValues(t, 11, remaining)
					require.NotEqual(t, available, decodeLendingEntry(t, f.env, f.vaultKey)["AssetsAvailable"])
					require.Equal(t, broker["CoverAvailable"], decodeLendingEntry(t, f.env, brokerKey)["CoverAvailable"])
				})
			}
		}
	}
}

func TestLoanPayOverdueFrozenBrokerPseudoAccount(t *testing.T) {
	for _, kind := range []string{"IOU", "MPT"} {
		for _, fix := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s fix=%t", kind, fix), func(t *testing.T) {
				f, loanKey, frozen := newFrozenPayeeLoan(t, kind, fix, "10")
				due := decodeLendingEntry(t, f.env, loanKey)["NextPaymentDueDate"].(uint32)
				f.env.CloseToParentCloseTime(due + 1)
				keys := []keylet.Keylet{loanKey, f.vaultKey, keylet.LoanBrokerByID(f.brokerKey)}
				before := make([]map[string]any, len(keys))
				for i, key := range keys {
					before[i] = decodeLendingEntry(t, f.env, key)
				}

				overdue := frozen
				if fix {
					overdue = jtx.TecEXPIRED
				}
				jtx.RequireTxClaimed(t, submitLoanPay(f, loanKey, f.amount(110), 0), overdue)
				jtx.RequireTxClaimed(t, submitLoanPay(f, loanKey, f.amount(110), lending.TfLoanLatePayment), frozen)
				for i, key := range keys {
					require.Equal(t, before[i], decodeLendingEntry(t, f.env, key))
				}
			})
		}
	}
}

func TestLoanPayFrozenBrokerPseudoAccountFeeRoundsToZero(t *testing.T) {
	for _, fix := range []bool{false, true} {
		t.Run(fmt.Sprintf("fix=%t", fix), func(t *testing.T) {
			f := newIOUBroker(t, newLendingV12Env(t, true), iouBrokerOptions{
				scale: 6, funds: 20_000_000_000, deposit: 1_000_000, cover: 9_000_000_000,
			})
			bigFeeLoan := requireLoanSet(t, f, 1, "12000", "1000000000", 12, 1000)
			smallFeeLoan := requireLoanSet(t, f, 2, "12000", "0.000001", 12, 1000)
			brokerKey := keylet.LoanBrokerByID(f.brokerKey)

			deepFreezeLoanSetTrustLine(t, f, f.owner.AccountID())
			jtx.RequireTxSuccess(t, submitLoanPay(f, bigFeeLoan, f.iou(1_000_001_000), 0))
			assertLendingField(t, "LoanBroker", decodeLendingEntry(t, f.env, brokerKey), "CoverAvailable", "10000000000")

			deepFreezeLoanSetTrustLine(t, f, loanBrokerPseudoAccount(t, f))
			setLendingV12(f.env, fix)
			result := submitLoanPay(f, smallFeeLoan, f.iou(1_001), 0)
			assertLendingField(t, "LoanBroker", decodeLendingEntry(t, f.env, brokerKey), "CoverAvailable", "10000000000")
			remaining := decodeLendingEntry(t, f.env, smallFeeLoan)["PaymentRemaining"]
			if fix {
				jtx.RequireTxSuccess(t, result)
				require.EqualValues(t, 11, remaining)
				return
			}
			jtx.RequireTxClaimed(t, result, jtx.TecFROZEN)
			require.EqualValues(t, 12, remaining)
		})
	}
}
