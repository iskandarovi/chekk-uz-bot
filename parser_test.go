package main

import "testing"

func TestParseMoney(t *testing.T) {
	cases := map[string]int64{
		"12 500": 12500, "12,500": 12500, "12.500": 12500,
		"1 250,00": 1250, "1.250,00": 1250, "1,250.00": 1250,
		"25000": 25000, "12.50": 12, "0": 0,
	}
	for input, want := range cases {
		if got := parseMoney(input); got != want {
			t.Errorf("parseMoney(%q)=%d; want %d", input, got, want)
		}
	}
}

func TestParseReceiptTotalAndItems(t *testing.T) {
	input := "NON 12 000\nSUT 15 000\nJAMI 27 000\nSana 07.12.2026"
	items, total := parseReceipt(input)
	if total != 27000 {
		t.Fatalf("total=%d; want 27000", total)
	}
	if len(items) != 2 {
		t.Fatalf("items=%d; want 2", len(items))
	}
}