package lending_test

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/accountset"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/payment"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
)

type fixedIOUFixture struct {
	env                                *jtx.TestEnv
	issuer, owner, depositor, borrower *jtx.Account
	vaultID, brokerID                  string
	vaultKey, brokerKey                keylet.Keylet
	redemption                         uint32
}

func lendingFixName(fix bool) string {
	if fix {
		return "with fixLendingProtocolV1_2"
	}
	return "without fixLendingProtocolV1_2"
}

func (f *fixedIOUFixture) usd(mantissa int64, exponent int) tx.Amount {
	return tx.NewIssuedAmount(mantissa, exponent, "USD", f.issuer.Address)
}

func newFixedIOUFixture(t *testing.T, fix bool, depositMantissa int64, depositExponent int, cover int64) *fixedIOUFixture {
	t.Helper()
	env := newVersionedLendingEnv(t, vault.VaultVersionFixedPrecision)
	if fix {
		env.EnableFeature("fixLendingProtocolV1_2")
		env.Close()
	}
	f := &fixedIOUFixture{
		env: env, issuer: jtx.NewAccount("fixed-issuer"), owner: jtx.NewAccount("fixed-owner"),
		depositor: jtx.NewAccount("fixed-depositor"), borrower: jtx.NewAccount("fixed-borrower"),
	}
	env.FundAmount(f.issuer, 10_000_000_000)
	jtx.RequireTxSuccess(t, env.Submit(accountset.AccountSet(f.issuer).AllowClawback().Build()))
	deposit := f.usd(depositMantissa, depositExponent)
	for _, holder := range []struct {
		account *jtx.Account
		funds   tx.Amount
	}{{f.owner, f.usd(100, 0)}, {f.depositor, deposit}, {f.borrower, f.usd(1, 7)}} {
		env.FundAmount(holder.account, 10_000_000_000)
		env.Trust(holder.account, f.usd(1, 12))
		jtx.RequireTxSuccess(t, env.Submit(payment.NewPayment(f.issuer.Address, holder.account.Address, holder.funds)))
	}

	sequence := env.Seq(f.owner)
	scale, kind, subscription := uint8(10), vault.VaultKindClosedEnded, env.NowRipple()+200
	f.redemption = subscription + 5_000
	create := vault.NewVaultCreate(f.owner.Address, tx.Asset{Currency: "USD", Issuer: f.issuer.Address})
	create.Common.Fee = reserveIncrement
	create.Scale, create.VaultKind = &scale, &kind
	create.SubscriptionDate, create.RedemptionDate = &subscription, &f.redemption
	jtx.RequireTxSuccess(t, env.Submit(create))
	f.vaultID, f.vaultKey = vaultID(f.owner, sequence), keylet.Vault(f.owner.AccountID(), sequence)
	jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(f.depositor.Address, f.vaultID, deposit)))

	sequence = env.Seq(f.owner)
	broker := lending.NewLoanBrokerSet(f.owner.Address, f.vaultID)
	if rate := uint32(1); cover != 0 {
		broker.CoverRateMinimum, broker.CoverRateLiquidation = &rate, &rate
	}
	jtx.RequireTxSuccess(t, env.Submit(broker))
	f.brokerID, f.brokerKey = brokerID(f.owner, sequence), keylet.LoanBroker(f.owner.AccountID(), sequence)
	if cover != 0 {
		jtx.RequireTxSuccess(t, env.Submit(lending.NewLoanBrokerCoverDeposit(f.owner.Address, f.brokerID, f.usd(cover, 0))))
	}
	env.CloseToParentCloseTime(subscription + 1)
	return f
}

func (f *fixedIOUFixture) lend(t *testing.T, principal string, sequence uint32) keylet.Keylet {
	t.Helper()
	closeRate, total, interval, grace := uint32(100_000), uint32(2), uint32(600), uint32(60)
	set := lending.NewLoanSet(f.borrower.Address, f.brokerID, principal)
	set.CloseInterestRate, set.PaymentTotal, set.PaymentInterval, set.GracePeriod = &closeRate, &total, &interval, &grace
	set.GetCommon().Fee = "20"
	jtx.RequireTxSuccess(t, submitCounterSignedLoanSet(t, f.env, f.borrower, f.owner, set))
	return keylet.Loan(f.brokerKey.Key, sequence)
}

func (f *fixedIOUFixture) payInFull(t *testing.T, loan keylet.Keylet) {
	t.Helper()
	pay := lending.NewLoanPay(f.borrower.Address, strings.ToUpper(hex.EncodeToString(loan.Key[:])), f.usd(5, 6))
	flags := lending.TfLoanFullPayment
	pay.GetCommon().Flags = &flags
	jtx.RequireTxSuccess(t, f.env.Submit(pay))
}

func TestLoanPayFixedPrecisionFloorsSeventeenDigitCredit(t *testing.T) {
	for _, fix := range []bool{false, true} {
		t.Run(lendingFixName(fix), func(t *testing.T) {
			f := newFixedIOUFixture(t, fix, 6000000000000003, -10, 0)
			loan := f.lend(t, "600000", 1)
			f.payInFull(t, loan)
			if got := decodeLendingEntry(t, f.env, f.vaultKey)["AssetsAvailable"]; got != "1199999.999999999" {
				t.Fatalf("AssetsAvailable = %v, want 1199999.999999999", got)
			}
		})
	}
}

func TestLoanDefaultFixedPrecisionTakesNoCoverJustUnderPowerOfTen(t *testing.T) {
	f := newFixedIOUFixture(t, false, 800000, 0, 50)
	paid := f.lend(t, "200000.9995999999", 1)
	defaulted := f.lend(t, "0.9996", 2)
	f.payInFull(t, paid)
	dueDate, ok := decodeLendingEntry(t, f.env, defaulted)["NextPaymentDueDate"].(uint32)
	if !ok {
		t.Fatal("Loan has no NextPaymentDueDate")
	}
	f.env.CloseToParentCloseTime(dueDate + 61)

	manage := lending.NewLoanManage(f.owner.Address, strings.ToUpper(hex.EncodeToString(defaulted.Key[:])))
	flags := lending.TfLoanDefault
	manage.GetCommon().Flags = &flags
	jtx.RequireTxSuccess(t, f.env.Submit(manage))
	assertLendingField(t, "LoanBroker", decodeLendingEntry(t, f.env, f.brokerKey), "CoverAvailable", "50")
	if got := decodeLendingEntry(t, f.env, f.vaultKey)["AssetsAvailable"]; got != "999999.9999999999" {
		t.Fatalf("AssetsAvailable = %v, want 999999.9999999999", got)
	}
}

func TestVaultDebitFixedPrecisionWithCoarserAssetsTotal(t *testing.T) {
	for _, fix := range []bool{false, true} {
		for _, kind := range []string{"withdraw", "clawback"} {
			for _, tc := range []struct {
				name     string
				mantissa int64
				exponent int
			}{
				{"onto a finer total scale", 300_000, 0},
				{"below the total scale", 3, -10},
				{"with a digit below the total scale", 1_230_000_000_007, -10},
			} {
				t.Run(lendingFixName(fix)+"/"+kind+"/"+tc.name, func(t *testing.T) {
					f := newFixedIOUFixture(t, fix, 8000000000000003, -10, 0)
					paid := f.lend(t, "400000", 1)
					f.lend(t, "400000", 2)
					f.payInFull(t, paid)
					before := decodeLendingEntry(t, f.env, f.vaultKey)
					assertLendingField(t, "Vault", before, "AssetsAvailable", "800000.0000000003")
					assertLendingField(t, "Vault", before, "AssetsTotal", "1200000")
					f.env.CloseToParentCloseTime(f.redemption + 1)

					amount := f.usd(tc.mantissa, tc.exponent)
					var debit tx.Transaction = vault.NewVaultWithdraw(f.depositor.Address, f.vaultID, amount)
					if kind == "clawback" {
						clawback := vault.NewVaultClawback(f.issuer.Address, f.vaultID, f.depositor.Address)
						clawback.Amount = &amount
						debit = clawback
					}
					jtx.RequireTxSuccess(t, f.env.Submit(debit))

					after := decodeLendingEntry(t, f.env, f.vaultKey)
					paidOut := matrixNumber(t, before, "AssetsAvailable").Sub(matrixNumber(t, after, "AssetsAvailable"))
					requested := state.NewXRPLNumberScaled(tc.mantissa, tc.exponent, state.MantissaScaleLarge, state.RoundToNearest)
					if paidOut.Signum() <= 0 || paidOut.Cmp(requested) > 0 {
						t.Fatalf("AssetsAvailable fell by %s, want more than zero and at most %s", paidOut, requested)
					}
				})
			}
		}
	}
}
