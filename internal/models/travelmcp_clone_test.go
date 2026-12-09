package models_test

import (
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestTravelMCPModelsCloneEveryReference(t *testing.T) {
	for _, model := range []any{&models.HotelResult{}, &models.Room{}, &models.GroundRoute{}, &models.PriceSource{}} {
		t.Run(reflect.TypeOf(model).Elem().Name(), func(t *testing.T) {
			original := reflect.ValueOf(model).Elem()
			testutil.FillRefs(t, original)
			copy := original.MethodByName("Clone").Call(nil)[0]
			addressable := reflect.New(copy.Type()).Elem()
			addressable.Set(copy)
			if got := testutil.SharedRefs(t, original, addressable); len(got) != 0 {
				t.Errorf("clone shares references: %v", got)
			}
			if !reflect.DeepEqual(original.Interface(), addressable.Interface()) {
				t.Error("clone changed source values")
			}
		})
	}
}
