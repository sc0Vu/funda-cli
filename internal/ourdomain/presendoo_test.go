package ourdomain

import (
	"errors"
	"testing"

	"github.com/sc0vu/funda-cli/internal/client"
	"github.com/sc0vu/funda-cli/internal/model"
)

const bwPrefix = "ourdomain-amsterdam-bullewijk"

func testProject(t *testing.T, withFields bool) *Project {
	t.Helper()
	var fields []byte
	if withFields {
		fields = readFixture(t, "presendoo-fields.json")
	}
	p, err := ParseProject(bwPrefix, readFixture(t, "presendoo-units.json"), readFixture(t, "presendoo-availabilities.json"), fields)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPresendooPrefix(t *testing.T) {
	for link, want := range map[string]string{
		"https://ourdomain-amsterdam-bullewijk.presendoo.app/?unit_type=[%22x%22]": bwPrefix,
		"https://OurDomain-X.presendoo.app/units/abc":                              "ourdomain-x",
		"https://thisisourdomain.securerc.co.uk/onlineleasing/x/floorplans.aspx":   "",
		"https://presendoo.app.evil.example/":                                      "",
		"":                                                                         "",
	} {
		if got := presendooPrefix(link); got != want {
			t.Errorf("%q: got %q, want %q", link, got, want)
		}
	}
	ref := model.ListingRef{URL: UnitURL(bwPrefix, "d154d2c9-ccb5-4b76-a9f9-f4d3a2c609b9")}
	if p, u, ok := unitRef(ref); !ok || p != bwPrefix || u != "d154d2c9-ccb5-4b76-a9f9-f4d3a2c609b9" {
		t.Errorf("unitRef: %q %q %v", p, u, ok)
	}
	if _, _, ok := unitRef(model.ListingRef{URL: baseURL + "/apartments-bullewijk/penthouse-collection"}); ok {
		t.Error("unit-type page taken for a flat")
	}
}

func TestPresendooBuildings(t *testing.T) {
	cards := ParseCards(readFixture(t, "book-now.html"))
	got := PresendooBuildings(cards, "amsterdam")
	if len(got) != 1 || got[0] != (Building{Prefix: bwPrefix, City: "amsterdam"}) {
		t.Fatalf("buildings: %+v", got)
	}
	if got := PresendooBuildings(cards, "utrecht"); len(got) != 0 {
		t.Errorf("utrecht: %+v", got)
	}
}

func TestParseProjectAndRefs(t *testing.T) {
	p := testProject(t, false)
	if len(p.Units) != 4 {
		t.Fatalf("units: %d", len(p.Units))
	}
	status := map[string]string{}
	for _, u := range p.Units {
		status[u.No] = u.Status
	}
	want := map[string]string{"15 A7": "available", "15 A14": "under option", "15 A1": "rented", "15 A50": "under option"}
	for no, s := range want {
		if status[no] != s {
			t.Errorf("%s: status %q, want %q", no, status[no], s)
		}
	}
	refs := UnitRefs(p, "amsterdam", now)
	r := refs[0]
	if r.ID != "amsterdam-bullewijk-15-a7" || r.URL != "https://ourdomain-amsterdam-bullewijk.presendoo.app/units/d154d2c9-ccb5-4b76-a9f9-f4d3a2c609b9" ||
		r.City != "amsterdam" || r.Source != Key || r.TransactionType != "rent" || !r.FirstSeenAt.Equal(now) {
		t.Errorf("ref: %+v", r)
	}
	// Without the fields response the list price is used.
	if p.Units[0].Price != 2450 || p.Units[0].Area != 0 {
		t.Errorf("unit without fields: %+v", p.Units[0])
	}
}

func TestUnitListing(t *testing.T) {
	p := testProject(t, true)
	ref := UnitRefs(p, "amsterdam", now)[0]
	l, d, err := UnitListing(p, ref, "d154d2c9-ccb5-4b76-a9f9-f4d3a2c609b9")
	if err != nil {
		t.Fatal(err)
	}
	want := model.Listing{
		Source: Key, ID: "amsterdam-bullewijk-15-a7", URL: ref.URL, ContactURL: ref.URL, City: "amsterdam", TransactionType: "rent",
		Address: "Hondsrugweg 15 A7 – 2-Bed Superior", PostalCode: "1101BK", Price: 2450, LivingArea: 94,
		Bedrooms: 2, Rooms: 3, EnergyLabel: "A+++", Status: "available",
	}
	if l != want {
		t.Errorf("listing:\n got %+v\nwant %+v", l, want)
	}
	if d.ServiceCost != 175 || d.Deposit != 4900 || d.RawConditions != "Unit type: 2-Bed Superior" {
		t.Errorf("details: %+v", d)
	}
	_, _, err = UnitListing(p, ref, "00000000-0000-0000-0000-000000000000")
	var se *client.HTTPStatusError
	if !errors.As(err, &se) || se.Code != 404 {
		t.Errorf("missing flat: %v", err)
	}
}

func TestParseProjectErrors(t *testing.T) {
	av := readFixture(t, "presendoo-availabilities.json")
	if _, err := ParseProject(bwPrefix, []byte(`{"data":[],"meta":{"total":0}}`), av, nil); err == nil {
		t.Error("empty unit list should fail")
	}
	if _, err := ParseProject(bwPrefix, []byte(`<html>`), av, nil); err == nil {
		t.Error("non-JSON should fail")
	}
	hidden := []byte(`{"data":[{"uuid":"u1","unit_no":"1","name":"X 1","price":"999","hide_price":true,"project_availability_uuid":"?"}]}`)
	p, err := ParseProject(bwPrefix, hidden, av, nil)
	if err != nil || p.Units[0].Price != 0 || p.Units[0].Status != "" {
		t.Errorf("hidden price / unknown status: %+v %v", p, err)
	}
}
