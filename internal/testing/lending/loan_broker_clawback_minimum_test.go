package lending_test

import (
	"encoding/hex"
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func TestLoanBrokerCoverClawbackKeepsMinimumCover(t *testing.T) {
	for _, version := range []uint8{vault.VaultVersionCashBasis, vault.VaultVersionFixedPrecision} {
		for _, fix := range []bool{false, true} {
			t.Run(fmt.Sprintf("version %d fix=%t", version, fix), func(t *testing.T) {
				env := newLendingV12Env(t, false)
				if version == vault.VaultVersionFixedPrecision {
					env.EnableFeature("LendingProtocolV1_3")
					env.Close()
				}
				f := newIOUBroker(t, env, iouBrokerOptions{
					scale: 10, funds: 3_000_000, deposit: 800_000, cover: 10_001,
					coverRate: 10_000, liquidationRate: 100_000,
				})
				require.EqualValues(t, version, decodeLendingEntry(t, env, f.vaultKey)["LEVersion"])
				requireCover := func(want string) {
					t.Helper()
					broker := decodeLendingEntry(t, env, keylet.LoanBrokerByID(f.brokerKey))
					assertLendingField(t, "LoanBroker", broker, "CoverAvailable", want)
				}

				loanA := requireLoanSet(t, f, 1, "90000", "", 1, 60)
				loanB := requireLoanSet(t, f, 2, "10000", "2000000", 2, 24*60*60)
				setLendingV12(env, fix)

				due := decodeLendingEntry(t, env, loanA)["NextPaymentDueDate"].(uint32)
				env.CloseToParentCloseTime(due + 61)
				manage := lending.NewLoanManage(f.owner.Address, hex.EncodeToString(loanA.Key[:]))
				manage.SetFlags(lending.TfLoanDefault)
				jtx.RequireTxSuccess(t, env.Submit(manage))
				requireCover("1")

				jtx.RequireTxSuccess(t, submitLoanPay(f, loanB, f.iou(2_005_000), 0))
				requireCover("2000001")

				requireLoanSet(t, f, 3, "1.0000000001", "", 1, 60)
				clawback := lending.NewLoanBrokerCoverClawback(f.issuer.Address)
				clawback.LoanBrokerID = &f.brokerID
				jtx.RequireTxSuccess(t, env.Submit(clawback))
				if fix {
					requireCover("500.100000001")
				} else {
					requireCover("500.1")
				}
			})
		}
	}
}
