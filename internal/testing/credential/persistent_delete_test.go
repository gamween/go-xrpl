package credential_test

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/credential"
)

func TestExpiredCredentialAcceptDeletesTheCredential(t *testing.T) {
	const credentialType = "efghi"
	for _, fix351 := range []bool{false, true} {
		t.Run(fmt.Sprintf("fixCleanup3_5_1=%t", fix351), func(t *testing.T) {
			issuer, subject := jtx.NewAccount("issuer"), jtx.NewAccount("subject")
			env := jtx.NewTestEnv(t)
			env.SetFeature("fixCleanup3_5_1", fix351)
			env.Fund(issuer, subject)
			env.Close()

			jtx.RequireTxSuccess(t, env.Submit(credential.CredentialCreateText(issuer, subject, credentialType).
				Expiration(env.NowRipple()).Build()))
			env.Close()
			jtx.RequireOwnerCount(t, env, issuer, 1)

			result := env.Submit(credential.CredentialAcceptText(subject, issuer, credentialType).Build())
			jtx.RequireTxClaimed(t, result, jtx.TecEXPIRED)
			env.Close()
			jtx.RequireDeleted(t, env, result, jtx.CredentialKeylet(subject, issuer, credentialType))
			jtx.RequireOwnerCount(t, env, issuer, 0)
			jtx.RequireOwnerCount(t, env, subject, 0)
		})
	}
}
