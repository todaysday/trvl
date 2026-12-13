package hotels

import (
	"encoding/base64"
	"encoding/binary"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Google can return HTTP 200 with its default dates and local currency when
// only the human-readable query parameters are present. Its HTML pages read
// the stay from the base64url-encoded protobuf in ts. Keep the plain fields
// too, and use the same stay on the search page, entity page and openable link.
func googleHTMLQuery(location string, opts HotelSearchOptions) url.Values {
	currency := strings.ToUpper(strings.TrimSpace(opts.Currency))
	if currency == "" {
		currency = "USD"
	}
	query := url.Values{
		"q": {location}, "hl": {"en"}, "dates": {opts.CheckIn + "," + opts.CheckOut},
		"currency": {currency}, "curr": {currency},
		"adults": {strconv.Itoa(hotelAdults(opts))}, "rooms": {strconv.Itoa(max(1, opts.Rooms))},
	}
	if len(opts.ChildrenAges) > 0 {
		query.Set("children", strconv.Itoa(len(opts.ChildrenAges)))
		query.Set("children_ages", joinInts(opts.ChildrenAges, ","))
	}
	if ts := googleHTMLStay(location, opts, currency); ts != "" {
		query.Set("ts", ts)
	}
	return query
}

// The stay uses only unsigned varints and length-delimited fields with
// single-byte tags. Years, durations and nested lengths can span several bytes.
type hotelTS []byte

func (m hotelTS) number(field byte, n int) hotelTS {
	return binary.AppendUvarint(append(m, field<<3), uint64(n))
}

func (m hotelTS) bytes(field byte, data []byte) hotelTS {
	m = binary.AppendUvarint(append(m, field<<3|2), uint64(len(data)))
	return append(m, data...)
}

func googleHTMLStay(location string, opts HotelSearchOptions, currency string) string {
	in, out, ok := stayDates(opts)
	adults := hotelAdults(opts)
	// Avoid expanding unbounded counts into a repeated guest field.
	if !ok || adults < 1 || adults > 100 || len(opts.ChildrenAges) > 100 {
		return ""
	}
	var party hotelTS
	for range adults {
		party = party.bytes(1, hotelTS{}.number(1, 3))
	}
	for _, age := range opts.ChildrenAges {
		if age < 0 || age > 17 {
			return ""
		}
		party = party.bytes(1, hotelTS{}.number(1, 2).number(2, age))
	}
	party = party.number(2, max(1, opts.Rooms))

	var place hotelTS
	if location != "" {
		place = place.bytes(2, hotelTS{}.bytes(7, []byte(location)))
	}
	place = place.bytes(3, nil)
	date := func(t time.Time) hotelTS {
		return hotelTS{}.number(1, t.Year()).number(2, int(t.Month())).number(3, t.Day())
	}
	// As in the AtySUc search payload, 3.2.2 holds both dates and nights,
	// 3.2.6 holds the child count and 5.1.7 specifies the currency.
	nights := int((out.Unix() - in.Unix()) / 86400)
	dates := hotelTS{}.bytes(1, date(in)).bytes(2, date(out)).number(3, nights)
	stay := hotelTS{}.bytes(2, dates).bytes(6, hotelTS{}.number(2, len(opts.ChildrenAges)))
	window := hotelTS{}.bytes(1, place).bytes(2, stay)
	filters := hotelTS{}.bytes(1, hotelTS{}.bytes(7, []byte(currency)))
	ts := hotelTS{}.number(1, googleRPCPropertyType(opts.PropertyType)).bytes(2, party).bytes(3, window).bytes(5, filters)
	return base64.RawURLEncoding.EncodeToString(ts)
}
