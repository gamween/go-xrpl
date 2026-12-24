package permissioneddex

import (
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	cred "github.com/LeJamon/go-xrpl/internal/testing/credential"
	"github.com/LeJamon/go-xrpl/internal/testing/payment"
	pd "github.com/LeJamon/go-xrpl/internal/testing/permissioneddomain"
	"github.com/LeJamon/go-xrpl/keylet"
)

func TestPathFailureDeletesExpiredDomainCredential(t *testing.T) {
	const validType, expiringType = "valid", "expiring"
	typeHex := func(credentialType string) string { return hex.EncodeToString([]byte(credentialType)) }

	for _, fix351 := range []bool{false, true} {
		t.Run(fmt.Sprintf("fixCleanup3_5_1=%t", fix351), func(t *testing.T) {
			env := jtx.NewTestEnv(t)
			env.SetFeature("fixCleanup3_5_1", fix351)
			dex := SetupPermissionedDEX(t, env)
			issuer, devin := jtx.NewAccount("issuer2"), jtx.NewAccount("devin")
			env.Fund(issuer, devin)
			env.Close()

			domain := keylet.PermissionedDomain(issuer.ID, env.Seq(issuer)).Key
			jtx.RequireTxSuccess(t, env.Submit(pd.DomainSet(issuer).
				Credential(issuer, typeHex(validType)).
				Credential(issuer, typeHex(expiringType)).Build()))
			env.Close()

			for _, account := range []*jtx.Account{dex.Alice, devin} {
				jtx.RequireTxSuccess(t, env.Submit(cred.CredentialCreateText(issuer, account, validType).Build()))
				jtx.RequireTxSuccess(t, env.Submit(cred.CredentialAcceptText(account, issuer, validType).Build()))
			}
			jtx.RequireTxSuccess(t, env.Submit(cred.CredentialCreateText(issuer, devin, expiringType).
				Expiration(env.NowRipple()+20).Build()))
			jtx.RequireTxSuccess(t, env.Submit(cred.CredentialAcceptText(devin, issuer, expiringType).Build()))
			env.AdvanceTime(40 * time.Second)
			env.Close()

			valid := jtx.CredentialKeylet(devin, issuer, validType)
			expired := jtx.CredentialKeylet(devin, issuer, expiringType)
			ownerCount := env.OwnerCount(devin)

			result := env.Submit(payment.PayIssued(devin, dex.Alice, dex.USD(10)).
				PathsCurrency("USD", dex.GW).
				SendMax(jtx.XRPTxAmountFromXRP(10)).
				DomainID(hex.EncodeToString(domain[:])).
				Build())
			jtx.RequireTxClaimed(t, result, "tecPATH_PARTIAL")
			env.Close()

			jtx.RequireNotDeleted(t, env, result, valid)
			jtx.RequireDeletion(t, env, result, expired, fix351)
			if fix351 {
				ownerCount--
			}
			jtx.RequireOwnerCount(t, env, devin, ownerCount)
		})
	}
}
