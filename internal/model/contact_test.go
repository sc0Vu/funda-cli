package model

import "testing"

func TestToListingContactURL(t *testing.T) {
	r := FundaListingResponse{}
	r.Identifiers.GlobalID = 8221649
	r.Identifiers.TinyID = "80030648"
	if got := r.ToListing().ContactURL; got != "https://www.funda.nl/makelaar-contact/?listingId=8221649" {
		t.Fatalf("got %q", got)
	}
	r = FundaListingResponse{}
	r.Advertising.TargetingOptions.GlobalID = " 8221650 "
	if got := r.ToListing().ContactURL; got != "https://www.funda.nl/makelaar-contact/?listingId=8221650" {
		t.Fatalf("targeting fallback got %q", got)
	}
	for _, bad := range []string{"", "abc", "-5", "0"} {
		r = FundaListingResponse{}
		r.Advertising.TargetingOptions.GlobalID = bad
		if got := r.ToListing().ContactURL; got != "" {
			t.Fatalf("global id %q: got %q, want empty", bad, got)
		}
	}
}
