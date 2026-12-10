package hacks

import (
	"github.com/MikkoParkkola/trvl/internal/ground"
	"testing"
)

func TestGroundSavingsKeepsParty(t *testing.T) {
	in := detectorInputFromGround(ground.HackComposeRequest{Passengers: 4})
	if in.Passengers != 4 || in.groundScope().Adults != 4 {
		t.Errorf("lost passengers: %+v", in)
	}
}
