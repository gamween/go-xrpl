package lmath

import (
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/protocol"
)

// LoanAccount holds the mutable loan values LoanMakePayment reads and updates,
// standing in for the Loan SLE proxies rippled mutates. The LoanPay transactor
// marshals the Loan ledger entry into this struct, calls LoanMakePayment, then
// writes the mutated fields back.
type LoanAccount struct {
	PrincipalOutstanding     N
	TotalValueOutstanding    N
	ManagementFeeOutstanding N
	PeriodicPayment          N
	PaymentRemaining         uint32
	PrevPaymentDueDate       uint32 // sfPreviousPaymentDueDate
	NextPaymentDueDate       uint32
	StartDate                uint32
	PaymentInterval          uint32
	LoanScale                int
	InterestRate             uint32
	LateInterestRate         uint32
	CloseInterestRate        uint32
	OverpaymentInterestRate  uint32
	OverpaymentFee           uint32 // rate, 1/10 bips
	LoanServiceFee           N
	LatePaymentFee           N
	ClosePaymentFee          N
	HasOverpaymentFlag       bool // lsfLoanOverpayment
	FixedPrecision           bool // the loan's vault is fixed-precision
}

// IsPaymentLate reports whether the payment due date has passed relative to now.
// fixCleanup340 makes the boundary exclusive: a payment at the due time is still
// on time, while the legacy behavior treats that same close time as late.
func IsPaymentLate(now, exp uint32, fixCleanup340 bool) bool {
	if fixCleanup340 {
		return now > exp
	}
	return now >= exp
}

// doPayment applies a payment's deltas to the loan and returns the parts paid
// (rippled detail::doPayment). now unused; the schedule advance uses the loan's
// own dates.
func doPayment(payment ExtendedPaymentComponents, loan *LoanAccount) LoanPaymentParts {
	if payment.SpecialCase == SpecialFinal {
		zero := zeroLike(loan.PrincipalOutstanding)
		loan.PaymentRemaining = 0
		loan.PrevPaymentDueDate = loan.NextPaymentDueDate
		loan.NextPaymentDueDate = 0
		loan.PrincipalOutstanding = zero
		loan.TotalValueOutstanding = zero
		loan.ManagementFeeOutstanding = zero
	} else {
		if payment.SpecialCase != SpecialExtra {
			loan.PaymentRemaining--
			loan.PrevPaymentDueDate = loan.NextPaymentDueDate
			loan.NextPaymentDueDate += loan.PaymentInterval
		}
		loan.PrincipalOutstanding = loan.PrincipalOutstanding.Sub(payment.TrackedPrincipalDelta)
		loan.TotalValueOutstanding = loan.TotalValueOutstanding.Sub(payment.TrackedValueDelta)
		loan.ManagementFeeOutstanding = loan.ManagementFeeOutstanding.Sub(payment.TrackedManagementFeeDelta)
	}
	return LoanPaymentParts{
		PrincipalPaid: payment.TrackedPrincipalDelta,
		InterestPaid:  payment.TrackedInterestPart().Add(payment.UntrackedInterest),
		ValueChange:   payment.UntrackedInterest,
		FeePaid:       payment.TrackedManagementFeeDelta.Add(payment.UntrackedManagementFee),
	}
}

// computeLatePayment builds the components for a late payment (rippled
// computeLatePayment). Returns the failing tec (tecTOO_SOON /
// tecINSUFFICIENT_PAYMENT) when the payment cannot be made.
func computeLatePayment(rules Rules, asset Asset, now uint32, loan *LoanAccount, periodic ExtendedPaymentComponents, amount N, managementFeeRate uint32) (ExtendedPaymentComponents, ter.Result) {
	if !IsPaymentLate(now, loan.NextPaymentDueDate, rules.FixCleanup3_4_0) {
		return ExtendedPaymentComponents{}, ter.TecTOO_SOON
	}
	// Other loans pay late interest on their whole principal from each due date.
	principalRepaid := loan.PrincipalOutstanding
	if rules.FixLendingProtocolV1_2 && loan.FixedPrecision {
		principalRepaid = periodic.TrackedPrincipalDelta
	}
	latePaymentInterest := lateInstalmentInterest(loan.PrincipalOutstanding, principalRepaid, loan.LateInterestRate,
		now, loan.NextPaymentDueDate, loan.PaymentInterval, rules.stepRounding())
	type interestParts struct{ interest, managementFee N }
	rounded, fits := ComputeIfRepresentable(rules, func() interestParts {
		charge := roundToAsset(asset, latePaymentInterest, loan.LoanScale, rules.chargeRounding(state.RoundToNearest))
		interest, managementFee := computeInterestAndFeeParts(rules, asset, charge, managementFeeRate, loan.LoanScale)
		return interestParts{interest, managementFee}
	})
	if !fits {
		return ExtendedPaymentComponents{}, ter.TecINSUFFICIENT_PAYMENT
	}
	late := newExtended(periodic.PaymentComponents,
		periodic.UntrackedManagementFee.Add(loan.LatePaymentFee).Add(rounded.managementFee),
		periodic.UntrackedInterest.Add(rounded.interest))
	if amount.Cmp(late.TotalDue) < 0 {
		return ExtendedPaymentComponents{}, ter.TecINSUFFICIENT_PAYMENT
	}
	return late, ter.TesSUCCESS
}

// computeFullPayment builds the components for an early full payment (rippled
// computeFullPayment). Returns tecKILLED (last payment can't be full) or
// tecINSUFFICIENT_PAYMENT.
func computeFullPayment(rules Rules, asset Asset, now uint32, principalOutstanding, managementFeeOutstanding, periodicPayment N, paymentRemaining, prevPaymentDate, startDate, paymentInterval, closeInterestRate uint32, loanScale int, totalInterestOutstanding, periodicRate, closePaymentFee, amount N, managementFeeRate uint32) (ExtendedPaymentComponents, ter.Result) {
	if paymentRemaining <= 1 {
		return ExtendedPaymentComponents{}, ter.TecKILLED
	}
	theoreticalPrincipal := loanPrincipalFromPeriodicPayment(rules, periodicPayment, periodicRate, paymentRemaining)
	fullPaymentInterest := ComputeFullPaymentInterest(rules, theoreticalPrincipal, periodicRate, now, paymentInterval, prevPaymentDate, startDate, closeInterestRate)
	interest := roundToAsset(asset, fullPaymentInterest, loanScale, rules.chargeRounding(state.RoundDownward))
	roundedFullInterest, roundedFullManagementFee := computeInterestAndFeeParts(rules, asset, interest, managementFeeRate, loanScale)
	full := newExtended(
		PaymentComponents{
			TrackedValueDelta:         principalOutstanding.Add(totalInterestOutstanding).Add(managementFeeOutstanding),
			TrackedPrincipalDelta:     principalOutstanding,
			TrackedManagementFeeDelta: managementFeeOutstanding,
			SpecialCase:               SpecialFinal,
		},
		closePaymentFee.Add(roundedFullManagementFee).Sub(managementFeeOutstanding),
		roundedFullInterest.Sub(totalInterestOutstanding))
	if amount.Cmp(full.TotalDue) < 0 {
		return ExtendedPaymentComponents{}, ter.TecINSUFFICIENT_PAYMENT
	}
	return full, ter.TesSUCCESS
}

// amortization is a loan's schedule at full precision.
type amortization struct {
	periodicPayment N
	principal       N
	payments        uint32
}

func (a amortization) value(mode state.RoundingMode) N {
	return a.periodicPayment.MulRounded(numULike(a.periodicPayment, a.payments), mode)
}

func (a amortization) interest(mode state.RoundingMode) N {
	return a.value(mode).AddRounded(a.principal.Negate(), mode)
}

// reamortizedValue carries over the rounding that the old value held over its payments.
func reamortizedValue(asset Asset, scale int, old LoanState, principal N, oldSchedule, newSchedule amortization) N {
	const up = state.RoundUpward
	carried := maxN(zeroLike(principal), old.ValueOutstanding.AddRounded(oldSchedule.value(state.RoundDownward).Negate(), up))
	value := roundToAsset(asset, newSchedule.value(up).AddRounded(carried, up), scale, up)
	return maxN(minN(value, old.ValueOutstanding), principal)
}

// reamortizedFee cuts the management fee without raising the interest due to the vault.
func reamortizedFee(asset Asset, scale int, old LoanState, interest N, feeRate uint32, oldSchedule, newSchedule amortization) N {
	const up = state.RoundUpward
	interestDrop := oldSchedule.interest(up).AddRounded(newSchedule.interest(state.RoundDownward).Negate(), up)
	feeCut := roundToAsset(asset, TenthBipsOfValueRounded(interestDrop, feeRate, up), scale, up)
	fee := maxN(old.ManagementFeeDue.Sub(feeCut), interest.Sub(old.InterestDue))
	return clampN(fee, zeroLike(fee), minN(old.ManagementFeeDue, interest))
}

// tryOverpayment re-amortizes the loan in a sandbox to validate an overpayment
// (rippled detail::tryOverpayment). ok=false with err==tesSUCCESS means the
// overpayment is silently ignored; err!=tesSUCCESS propagates.
func tryOverpayment(rules Rules, asset Asset, loanScale int, overpaymentComponents ExtendedPaymentComponents, roundedOldState LoanState, periodicPayment, periodicRate N, paymentRemaining uint32, managementFeeRate uint32) (parts LoanPaymentParts, props LoanProperties, ok bool, err ter.Result) {
	theoreticalState := computeTheoreticalLoanState(rules, periodicPayment, periodicRate, paymentRemaining, managementFeeRate)
	errors := subStates(roundedOldState, theoreticalState)
	newTheoreticalPrincipal := maxN(theoreticalState.PrincipalOutstanding.Sub(overpaymentComponents.TrackedPrincipalDelta), zeroLike(theoreticalState.PrincipalOutstanding))
	newLoanProperties := ComputeLoanPropertiesRate(rules, asset, newTheoreticalPrincipal, periodicRate, paymentRemaining, managementFeeRate, loanScale)
	newTheoreticalState := addStateDeltas(
		computeTheoreticalLoanState(rules, newLoanProperties.PeriodicPayment, periodicRate, paymentRemaining, managementFeeRate),
		errors)
	if rules.FixCleanup3_2_0 {
		// Pin the new principal to the exact reduction (old principal minus the
		// overpayment's principal portion) and re-derive the management fee from
		// the exact interest gross, instead of the lossy (P*factor)/factor
		// round-trip computeTheoreticalLoanState would otherwise use.
		principal := roundedOldState.PrincipalOutstanding.Sub(overpaymentComponents.TrackedPrincipalDelta)
		managementFee := tenthBipsOfValue(newTheoreticalState.ValueOutstanding.Sub(principal), managementFeeRate)
		newTheoreticalState = ConstructLoanState(newTheoreticalState.ValueOutstanding, principal, managementFee)
	}

	principalOutstanding := clampN(roundToAsset(asset, newTheoreticalState.PrincipalOutstanding, loanScale, state.RoundUpward), zeroLike(roundedOldState.PrincipalOutstanding), roundedOldState.PrincipalOutstanding)
	if rules.FixLendingProtocolV1_2 && !gtZero(principalOutstanding) {
		return LoanPaymentParts{}, LoanProperties{}, false, ter.TesSUCCESS
	}
	var totalValueOutstanding, managementFeeOutstanding N
	switch {
	case !rules.FixLendingProtocolV1_2:
		totalValueOutstanding = clampN(roundToAsset(asset, principalOutstanding.Add(newTheoreticalState.InterestOutstanding()), loanScale, state.RoundUpward), zeroLike(roundedOldState.ValueOutstanding), roundedOldState.ValueOutstanding)
		managementFeeOutstanding = clampN(roundToAssetNearest(asset, newTheoreticalState.ManagementFeeDue, loanScale), zeroLike(roundedOldState.ManagementFeeDue), roundedOldState.ManagementFeeDue)
	case periodicRate.IsZero():
		totalValueOutstanding, managementFeeOutstanding = principalOutstanding, zeroLike(principalOutstanding)
	default:
		oldSchedule := amortization{periodicPayment, theoreticalState.PrincipalOutstanding, paymentRemaining}
		newSchedule := amortization{newLoanProperties.PeriodicPayment, newTheoreticalPrincipal, paymentRemaining}
		totalValueOutstanding = reamortizedValue(asset, loanScale, roundedOldState, principalOutstanding, oldSchedule, newSchedule)
		managementFeeOutstanding = reamortizedFee(asset, loanScale, roundedOldState, totalValueOutstanding.Sub(principalOutstanding), managementFeeRate, oldSchedule, newSchedule)
	}

	roundedNewState := ConstructLoanState(totalValueOutstanding, principalOutstanding, managementFeeOutstanding)
	newLoanProperties.LoanState = roundedNewState

	if t := CheckLoanGuards(asset, principalOutstanding, roundedNewState.InterestOutstanding().Signum() != 0, paymentRemaining, newLoanProperties); t != ter.TesSUCCESS {
		return LoanPaymentParts{}, LoanProperties{}, false, ter.TesSUCCESS
	}
	if newLoanProperties.PeriodicPayment.Signum() <= 0 || newLoanProperties.LoanState.ValueOutstanding.Signum() <= 0 || newLoanProperties.LoanState.ManagementFeeDue.Signum() < 0 {
		return LoanPaymentParts{}, LoanProperties{}, false, ter.TesSUCCESS
	}

	deltas := subStates(roundedOldState, roundedNewState)
	valueChange := deltas.Interest.Negate()
	if gtZero(valueChange) {
		return LoanPaymentParts{}, LoanProperties{}, false, ter.TesSUCCESS
	}
	parts = LoanPaymentParts{
		PrincipalPaid: deltas.Principal,
		InterestPaid:  overpaymentComponents.UntrackedInterest,
		ValueChange:   valueChange.Add(overpaymentComponents.UntrackedInterest),
		FeePaid:       overpaymentComponents.UntrackedManagementFee.Add(overpaymentComponents.TrackedManagementFeeDelta),
	}
	return parts, newLoanProperties, true, ter.TesSUCCESS
}

// doOverpayment validates and commits an overpayment to the loan (rippled
// detail::doOverpayment).
func doOverpayment(rules Rules, asset Asset, loanScale int, overpaymentComponents ExtendedPaymentComponents, loan *LoanAccount, periodicRate N, paymentRemaining uint32, managementFeeRate uint32) (LoanPaymentParts, bool, ter.Result) {
	loanState := ConstructLoanState(loan.TotalValueOutstanding, loan.PrincipalOutstanding, loan.ManagementFeeOutstanding)
	parts, newProps, ok, err := tryOverpayment(rules, asset, loanScale, overpaymentComponents, loanState, loan.PeriodicPayment, periodicRate, paymentRemaining, managementFeeRate)
	if !ok {
		return LoanPaymentParts{}, false, err
	}
	newRoundedLoanState := newProps.LoanState
	if loan.PrincipalOutstanding.Cmp(newRoundedLoanState.PrincipalOutstanding) <= 0 {
		return LoanPaymentParts{}, false, ter.TesSUCCESS
	}
	loan.TotalValueOutstanding = newRoundedLoanState.ValueOutstanding
	loan.PrincipalOutstanding = newRoundedLoanState.PrincipalOutstanding
	loan.ManagementFeeOutstanding = newRoundedLoanState.ManagementFeeDue
	loan.PeriodicPayment = newProps.PeriodicPayment
	return parts, true, ter.TesSUCCESS
}

// LoanMakePayment applies a payment to the loan and returns the breakdown of
// amounts paid, mutating loan in place (rippled loanMakePayment). now is the
// parent close time in Ripple-epoch seconds. A result other than tesSUCCESS is a
// failure; loan must not be persisted in that case.
func LoanMakePayment(rules Rules, asset Asset, now uint32, loan *LoanAccount, managementFeeRate uint32, amount N, paymentType LoanPaymentType) (LoanPaymentParts, ter.Result) {
	if loan.PaymentRemaining == 0 || loan.PrincipalOutstanding.IsZero() {
		return LoanPaymentParts{}, ter.TecKILLED
	}
	if loan.NextPaymentDueDate == 0 {
		return LoanPaymentParts{}, ter.TecINTERNAL
	}
	loanScale := loan.LoanScale
	periodicRate := loanPeriodicRateLike(loan.PrincipalOutstanding, loan.InterestRate, loan.PaymentInterval, state.RoundToNearest)

	if paymentType != PaymentLate && IsPaymentLate(now, loan.NextPaymentDueDate, rules.FixCleanup3_4_0) {
		return LoanPaymentParts{}, ter.TecEXPIRED
	}

	if paymentType == PaymentFull {
		closePaymentFee := roundToAssetNearest(asset, loan.ClosePaymentFee, loanScale)
		roundedLoanState := ConstructLoanState(loan.TotalValueOutstanding, loan.PrincipalOutstanding, loan.ManagementFeeOutstanding)
		full, t := computeFullPayment(rules, asset, now, loan.PrincipalOutstanding, loan.ManagementFeeOutstanding, loan.PeriodicPayment,
			loan.PaymentRemaining, loan.PrevPaymentDueDate, loan.StartDate, loan.PaymentInterval, loan.CloseInterestRate,
			loanScale, roundedLoanState.InterestDue, periodicRate, closePaymentFee, amount, managementFeeRate)
		if t != ter.TesSUCCESS {
			return LoanPaymentParts{}, t
		}
		return doPayment(full, loan), ter.TesSUCCESS
	}

	periodicOf := func() ExtendedPaymentComponents {
		return newExtended(computePaymentComponents(rules, asset, loanScale, loan.TotalValueOutstanding, loan.PrincipalOutstanding,
			loan.ManagementFeeOutstanding, loan.PeriodicPayment, periodicRate, loan.PaymentRemaining, managementFeeRate),
			loan.LoanServiceFee, zeroLike(loan.LoanServiceFee))
	}
	periodic := periodicOf()

	if paymentType == PaymentLate {
		late, t := computeLatePayment(rules, asset, now, loan, periodic, amount, managementFeeRate)
		if t != ter.TesSUCCESS {
			return LoanPaymentParts{}, t
		}
		return doPayment(late, loan), ter.TesSUCCESS
	}

	totalParts := newParts(loan.PrincipalOutstanding)
	totalPaid := zeroLike(loan.PrincipalOutstanding)
	numPayments := 0
	fitsWith := func(next N) bool {
		return !rules.FixLendingProtocolV1_2 || fitsAtLoanScale(asset, totalPaid.AddRounded(next, state.RoundUpward), loanScale)
	}
	for amount.Cmp(totalPaid.Add(periodic.TotalDue)) >= 0 && loan.PaymentRemaining > 0 && numPayments < protocol.LoanMaximumPaymentsPerTransaction {
		// The first instalment is always paid.
		if numPayments > 0 && !fitsWith(periodic.TotalDue) {
			break
		}
		totalPaid = totalPaid.Add(periodic.TotalDue)
		p := doPayment(periodic, loan)
		totalParts.add(p)
		numPayments++
		if periodic.SpecialCase == SpecialFinal {
			break
		}
		periodic = periodicOf()
	}
	if numPayments == 0 {
		return LoanPaymentParts{}, ter.TecINSUFFICIENT_PAYMENT
	}

	// Post-fixCleanup3_1_3: truncate the raw Amount to the loan scale before
	// deriving the overpayment, so dust below the asset's precision is ignored.
	roundedAmount := amount
	if rules.FixCleanup3_1_3 {
		roundedAmount = RoundAssetTowardsZero(asset, amount, loanScale)
	}
	if paymentType == PaymentOverpayment && loan.HasOverpaymentFlag && loan.PaymentRemaining > 0 &&
		totalPaid.Cmp(roundedAmount) < 0 && numPayments < protocol.LoanMaximumPaymentsPerTransaction {
		overpaymentRaw := minN(roundedAmount.Sub(totalPaid), loan.TotalValueOutstanding)
		// Post-fixCleanup3_2_0: round the overpayment down to the loan scale; the
		// result can be zero, in which case there is nothing to process.
		overpayment := overpaymentRaw
		if rules.FixCleanup3_2_0 {
			overpayment = roundToAsset(asset, overpaymentRaw, loanScale, state.RoundDownward)
		}
		if (!rules.FixCleanup3_2_0 || gtZero(overpayment)) && fitsWith(overpayment) {
			overpaymentComponents := computeOverpaymentComponents(rules, asset, loanScale, overpayment, loan.OverpaymentInterestRate, loan.OverpaymentFee, managementFeeRate)
			if gtZero(overpaymentComponents.TrackedPrincipalDelta) {
				oParts, ok, err := doOverpayment(rules, asset, loanScale, overpaymentComponents, loan, periodicRate, loan.PaymentRemaining, managementFeeRate)
				if ok {
					totalParts.add(oParts)
				} else if err != ter.TesSUCCESS {
					return LoanPaymentParts{}, err
				}
			}
		}
	}
	return totalParts, ter.TesSUCCESS
}
