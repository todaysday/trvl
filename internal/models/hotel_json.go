package models

import "encoding/json"

// Keep the internal zero sentinel out of public prices. The same flattened
// fields are embedded in the MCP response with room details.
type hotelFields HotelResult

type HotelJSON struct {
	*hotelFields
	Price *float64 `json:"price"`
}

func (h HotelResult) JSONFields() HotelJSON {
	row := HotelJSON{hotelFields: (*hotelFields)(&h)}
	if h.Price > 0 {
		row.Price = &row.hotelFields.Price
	} else {
		row.PriceProvenance = PriceUnavailable
	}
	return row
}

func (h HotelResult) MarshalJSON() ([]byte, error) {
	return json.Marshal(h.JSONFields())
}

// HotelSources encodes missing hotel quotes as null. The same PriceSource
// is used for other products where a zero fare can be meaningful.
type HotelSources []PriceSource

func (sources HotelSources) MarshalJSON() ([]byte, error) {
	type quote struct {
		*PriceSource
		Price *float64 `json:"price"`
	}
	if sources == nil {
		return []byte("null"), nil
	}
	out := make([]quote, len(sources))
	for i := range sources {
		s := &sources[i]
		if s.Price > 0 {
			out[i] = quote{s, &s.Price}
			continue
		}
		observation := *s
		observation.Provenance = PriceUnavailable
		observation.PriceBasis, observation.PriceConfidence, observation.Freshness = "", "", ""
		out[i] = quote{PriceSource: &observation}
	}
	return json.Marshal(out)
}
