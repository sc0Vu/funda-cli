package model

import (
	"reflect"
	"testing"
)

func TestParsePostcodes(t *testing.T) {
	got, err := ParsePostcodes(" 3511 ab, 35 ,3512A,,1012")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"3511AB", "35", "3512A", "1012"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	got, err = ParsePostcodes("1181-1189, 3511 aa - 3511 kz,3513-3513")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"1181-1189", "3511AA-3511KZ", "3513"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ranges: got %v want %v", got, want)
	}
	for _, bad := range []string{"0123", "35AB", "3511ABC", "35111", "utrecht", "1189-1181", "1181-12", "1181-", "-1189", "1181-1189-1190"} {
		if _, err := ParsePostcodes(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestMatchPostcode(t *testing.T) {
	areas := []string{"3511", "3584CS"}
	cases := map[string]bool{"3511AB": true, "3511 zz": true, "3512AB": false, "3584CS": true, "3584CT": false, "": false}
	for pc, want := range cases {
		if got := MatchPostcode(pc, areas); got != want {
			t.Errorf("MatchPostcode(%q) = %v want %v", pc, got, want)
		}
	}
	ranges := []string{"1181-1189", "3511AA-3511KZ"}
	for pc, want := range map[string]bool{"1181AB": true, "1185": true, "1189ZZ": true, "1180ZZ": false, "1190AA": false, "3511KZ": true, "3511LA": false, "118": false} {
		if got := MatchPostcode(pc, ranges); got != want {
			t.Errorf("range MatchPostcode(%q) = %v want %v", pc, got, want)
		}
	}
	if !MatchPostcode("", nil) {
		t.Error("empty area list must match everything")
	}
	if FormatPostcode("3511ab") != "3511 AB" || FormatPostcode("3511") != "3511" {
		t.Error("format")
	}
}

func TestToListingPostcode(t *testing.T) {
	r := FundaListingResponse{AddressDetails: AddressDetails{PostCode: "3511 ab"}}
	if got := r.ToListing().PostalCode; got != "3511AB" {
		t.Fatalf("got %q", got)
	}
	r = FundaListingResponse{}
	r.Advertising.TargetingOptions.PostCode = "1012ab"
	if got := r.ToListing().PostalCode; got != "1012AB" {
		t.Fatalf("fallback got %q", got)
	}
}
