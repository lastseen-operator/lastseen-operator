// Package bench is the falsification and usefulness benchmark described in
// docs/BENCHMARK_SPEC.md. It drives the real reconciler and the real PostgreSQL
// session classification against simulated clusters, clocks and sessions.
package bench

import "math"

// Alpha is the one-sided error level of every reported upper bound (95%).
const Alpha = 0.05

// RuleOfThree approximates the 95% upper bound when zero events were seen.
// It is only meaningful for k = 0.
func RuleOfThree(n int) float64 {
	if n <= 0 {
		return 1
	}
	return math.Min(1, 3/float64(n))
}

// UpperBound95 is the exact one-sided 95% Clopper-Pearson upper bound for k
// events in n trials. For k = 0 it equals 1 - 0.05^(1/n).
func UpperBound95(k, n int) float64 {
	if n <= 0 || k >= n {
		return 1
	}
	if k <= 0 {
		return 1 - math.Pow(Alpha, 1/float64(n))
	}
	lo, hi := float64(k)/float64(n), 1.0
	for range 100 {
		mid := (lo + hi) / 2
		if binomialCDF(k, n, mid) > Alpha {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi
}

// binomialCDF is P(X <= k) for X ~ Binomial(n, p) with 0 < p < 1.
func binomialCDF(k, n int, p float64) float64 {
	lgamma := func(x int) float64 {
		v, _ := math.Lgamma(float64(x))
		return v
	}
	sum := 0.0
	for i := 0; i <= k; i++ {
		sum += math.Exp(lgamma(n+1) - lgamma(i+1) - lgamma(n-i+1) +
			float64(i)*math.Log(p) + float64(n-i)*math.Log1p(-p))
	}
	return math.Min(1, sum)
}
