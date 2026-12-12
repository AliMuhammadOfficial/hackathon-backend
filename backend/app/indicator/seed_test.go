package indicator

import (
	"math"
	"testing"
)

// apiCloses are the monthly closes of one stock since its listing, as the
// API returns them. The API pads the warm-up with zeros, so the first row of
// each case below is the first value it defines.
var apiCloses = []float64{
	53.52000, 49.29000, 61.5, 75.14500, 70.67000, 141.039993,
	124.99000, 101.21000, 120.52000, 163.62000, 144.17000, 132.88000,
	143.0099945, 141.30000, 134.28999, 123.36000, 159.55000, 131.69000,
	106.79000, 114.050003, 124.54000, 161.74001, 141.375, 138.31000,
	141.49001, 169.82001, 135.56000, 109.31000, 105.36000, 127.45000,
	151.28000, 210.32001, 353.29001, 354.57001, 239.69000, 241.91000,
	289.66000, 205.97000, 171.32001, 156.95000,
}

// apiSeedCases hold the first API values of each indicator over apiCloses:
// the 0-based candle of the first row and the outputs of the first rows in
// Outputs order.
var apiSeedCases = []struct {
	name   string
	params map[string]string
	first  int
	rows   [][]float64
}{
	{"sma", nil, 8, [][]float64{{88.65389}, {100.88722}, {111.42944}, {119.36055}, {126.90111}}},
	{"sma", map[string]string{"time_period": "5"}, 4, [][]float64{{62.024999}, {79.52900}, {94.66900}, {102.61100}, {111.68600}}},
	{"ema", nil, 8, [][]float64{{88.65389}, {103.64711}, {111.75169}, {115.97735}, {121.38388}}},
	{"ema", map[string]string{"time_period": "5"}, 4, [][]float64{{62.024999}, {88.36333}, {100.57222}, {100.78481}, {107.36321}}},
	{"rsi", nil, 14, [][]float64{{65.72870}, {62.84755}, {67.86959}, {61.030237}, {55.63409}}},
	{"rsi", map[string]string{"time_period": "5"}, 5, [][]float64{{91.70399}, {76.98462}, {59.34366}, {67.015630}, {78.39191}}},
	{"macd", nil, 32, [][]float64{{30.16499, 6.032999, 0}, {42.12961, 13.25232, 28.87729}, {41.85928, 18.97371, 22.88557}, {41.34754, 23.44848, 17.89906}, {44.28453, 27.61569, 16.66884}}},
	{"macd", map[string]string{"fast_period": "3", "signal_period": "4", "slow_period": "6"}, 7, [][]float64{{15.16954, 6.067817, 0}, {13.52698, 9.051483, 4.47550}, {20.24364, 13.52835, 6.71530}, {15.58264, 14.35007, 1.23258}, {9.27263, 12.31909, -3.046464}}},
	{"macd", map[string]string{"fast_period": "5", "signal_period": "3", "slow_period": "10"}, 10, [][]float64{{27.25233, 13.62616, 0}, {22.41045, 18.018305, 4.39214}, {19.94606, 18.98218, 0.96387526}, {17.13390, 18.058041, -0.92413941}, {13.49946, 15.77875, -2.27929}}},
	{"macd", map[string]string{"fast_period": "2", "signal_period": "1", "slow_period": "5"}, 3, [][]float64{{69.47500, 69.47500, 0}, {8.24667, 8.24667, 0}, {29.087220, 29.087220, 0}, {21.90463, 21.90463, 0}, {7.51414, 7.51414, 0}}},
	{"macd", map[string]string{"fast_period": "4", "signal_period": "2", "slow_period": "7"}, 6, [][]float64{{24.64479, 16.42986, 0}, {17.62220, 17.22475, 0.39744515}, {15.59631, 16.13912, -0.54281424}, {19.59003, 18.43973, 1.15030}, {16.51070, 17.15371, -0.64300898}}},
	{"bbands", nil, 19, [][]float64{{182.88440, 114.62975, 46.37510}, {180.47859, 118.18075, 55.88291}, {180.23786, 123.80325, 67.36864}, {176.85288, 127.79700, 78.74112}, {173.78327, 130.95525, 88.12723}}},
	{"bbands", map[string]string{"sd": "1.5", "time_period": "5"}, 4, [][]float64{{76.74735, 62.024999, 47.30265}, {127.53249, 79.52900, 31.52550}, {142.70158, 94.66900, 46.63641}, {143.71307, 102.61100, 61.50892}, {147.86525, 111.68600, 75.50674}}},
	{"roc", nil, 9, [][]float64{{205.71748}, {192.49340}, {116.065049}, {90.31206}, {99.94341}}},
	{"roc", map[string]string{"time_period": "5"}, 5, [][]float64{{163.52764}, {153.58084}, {64.56910}, {60.38326}, {131.52681}}},
}

// nearAPI allows the API's rounding: a millionth relative, or 1e-5 absolute for
// values near zero.
func nearAPI(got, want float64) bool {
	diff := math.Abs(got - want)
	return diff <= 1e-5 || diff <= 1e-6*math.Abs(want)
}

func TestSeedingMatchesAPI(t *testing.T) {
	for _, tc := range apiSeedCases {
		ind := mustNew(t, tc.name, tc.params)
		for i, c := range apiCloses[:tc.first+len(tc.rows)] {
			ind.Update(c)
			_, ready := ind.Value("")
			if ready != (i >= tc.first) {
				t.Errorf("%s %v: ready = %v after %d closes, API's first value is at close %d",
					tc.name, tc.params, ready, i+1, tc.first+1)
				break
			}
			if i < tc.first {
				continue
			}
			for j, output := range Outputs(tc.name) {
				got, ok := ind.Value(output)
				if want := tc.rows[i-tc.first][j]; !ok || !nearAPI(got, want) {
					t.Errorf("%s %v close %d: %s = %v (%v), API %v", tc.name, tc.params, i+1, output, got, ok, want)
				}
			}
		}
	}
}
