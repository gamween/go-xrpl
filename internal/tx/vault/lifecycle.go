package vault

import "github.com/LeJamon/go-xrpl/amendment"

const (
	VaultKindOpenEnded   uint8 = 0
	VaultKindClosedEnded uint8 = 1
)

// VaultPhase is the lifecycle phase of a closed-ended vault at a ledger's
// parent close time.
type VaultPhase uint8

const (
	VaultPhaseNoPhase VaultPhase = iota
	VaultPhaseSubscription
	VaultPhaseInvestment
	VaultPhaseRedemption
)

const (
	legacyMinClosedEndedInvestmentPeriod uint64 = 180
	minClosedEndedInvestmentPeriod       uint64 = 481
	maxClosedEndedInvestmentPeriod       uint64 = 946_708_560

	// legacyLoanRedemptionBuffer runs from a loan's final due date,
	// loanRedemptionBuffer from the end of its final grace period.
	legacyLoanRedemptionBuffer uint64 = 60
	loanRedemptionBuffer       uint64 = 121
)

// IsValidClosedEndedGap reports whether the redemption date is in the allowed
// half-open interval after the subscription date. The subtraction is widened
// before it is performed so uint32 wraparound cannot make an invalid gap pass.
// Nil rules select the minimum that applies without fixLendingProtocolV1_2.
func IsValidClosedEndedGap(rules *amendment.Rules, subscriptionDate, redemptionDate uint32) bool {
	if redemptionDate < subscriptionDate {
		return false
	}
	gap := uint64(redemptionDate) - uint64(subscriptionDate)
	minimum := legacyMinClosedEndedInvestmentPeriod
	if rules != nil && rules.Enabled(amendment.FeatureFixLendingProtocolV1_2) {
		minimum = minClosedEndedInvestmentPeriod
	}
	return gap >= minimum && gap < maxClosedEndedInvestmentPeriod
}

// IsValidClosedEndedLoanSchedule reports whether a loan ends early enough before the vault's redemption date.
func IsValidClosedEndedLoanSchedule(rules *amendment.Rules, startDate, paymentInterval, paymentTotal, gracePeriod, redemptionDate uint32) bool {
	finalDueDate := uint64(startDate) + uint64(paymentInterval)*uint64(paymentTotal)
	if finalDueDate > uint64(redemptionDate) {
		return false
	}
	// Adding the buffer to finalDueDate could wrap.
	timeToRedemption := uint64(redemptionDate) - finalDueDate
	if rules == nil || !rules.Enabled(amendment.FeatureFixLendingProtocolV1_2) {
		return timeToRedemption >= legacyLoanRedemptionBuffer
	}
	return timeToRedemption >= uint64(gracePeriod)+loanRedemptionBuffer
}

// GetVaultPhase derives the phase from persisted lifecycle fields. Legacy and
// open-ended vaults have no phase. Subscription includes its boundary; the
// redemption boundary belongs to Redemption.
func GetVaultPhase(kind uint8, subscriptionDate, redemptionDate *uint32, now uint32) VaultPhase {
	if kind != VaultKindClosedEnded {
		return VaultPhaseNoPhase
	}
	if subscriptionDate == nil || now <= *subscriptionDate {
		return VaultPhaseSubscription
	}
	if redemptionDate == nil || now < *redemptionDate {
		return VaultPhaseInvestment
	}
	return VaultPhaseRedemption
}
