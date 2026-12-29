package offer

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/payment"
)

func TestUncrossedOfferWithoutReserveKeepsStaleRemoval(t *testing.T) {
	for _, fix351 := range []bool{false, true} {
		t.Run(fmt.Sprintf("fixCleanup3_5_1=%t", fix351), func(t *testing.T) {
			env := jtx.NewTestEnvBacked(t)
			env.SetFeature("fixCleanup3_5_1", fix351)
			gw, maker, taker, unfunded := jtx.NewAccount("gateway"), jtx.NewAccount("maker"), jtx.NewAccount("taker"), jtx.NewAccount("unfunded")
			for _, a := range []*jtx.Account{gw, maker, unfunded} {
				env.FundAmount(a, uint64(jtx.XRP(10_000)))
			}
			env.FundAmount(taker, Reserve(env, 3)+2*env.BaseFee())
			env.Close()
			env.Trust(maker, jtx.USD(gw, 1_000))
			env.Trust(taker, jtx.USD(gw, 1_000))
			env.Trust(taker, jtx.EUR(gw, 1_000))
			env.Trust(unfunded, jtx.USD(gw, 1_000))
			env.Close()
			jtx.RequireTxSuccess(t, env.Submit(payment.PayIssued(gw, maker, jtx.USD(gw, 10)).Build()))
			jtx.RequireTxSuccess(t, env.Submit(payment.PayIssued(gw, taker, jtx.EUR(gw, 10)).Build()))
			env.Close()
			jtx.RequireTxSuccess(t, env.Submit(OfferCreate(maker, jtx.EUR(gw, 1), jtx.USD(gw, 1)).Build()))
			env.Close()
			for _, owner := range []*jtx.Account{unfunded, taker} {
				jtx.RequireTxSuccess(t, env.Submit(payment.PayIssued(gw, owner, jtx.USD(gw, 2)).Build()))
				jtx.RequireTxSuccess(t, env.Submit(OfferCreate(owner, jtx.EUR(gw, 1), jtx.USD(gw, 2)).Build()))
			}
			jtx.RequireTxSuccess(t, env.Submit(payment.PayIssued(unfunded, gw, jtx.USD(gw, 2)).Build()))
			env.Close()

			env.Noop(taker)
			env.Noop(taker)
			env.Close()
			result := env.Submit(OfferCreate(taker,
				jtx.IssuedCurrencyFromMantissa(gw, "USD", 1_000_000_000_000_000, 15),
				jtx.IssuedCurrencyFromMantissa(gw, "EUR", 1_000_000_000_000_000, 15)).Build())
			jtx.RequireTxClaimed(t, result, jtx.TecINSUF_RESERVE_OFFER)
			env.Close()

			wantUnfunded := uint32(1)
			if fix351 {
				wantUnfunded = 0
			}
			RequireOfferCount(t, env, unfunded, wantUnfunded)
			RequireOfferCount(t, env, taker, 1)
			jtx.RequireIOUBalance(t, env, taker, gw, "EUR", 10)
		})
	}
}
