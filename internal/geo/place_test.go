package geo

import (
	"context"
	"errors"
	"testing"
)

func TestPlacesResolveMapsRows(t *testing.T) {
	store := &fakeStore{places: []PlaceRow{
		{
			ID: "W1", Name: "Гомель", Level: LevelCity, Kind: KindAdmin, AreaM2: 100,
			Lat: 52.4, Lon: 31.0, MatchRank: 2,
			Parents: []PlaceParent{{ID: "W2", Name: "Гомельская область", Level: LevelOblast}},
		},
		{ID: "W3", Name: "Гомельская область", Level: LevelOblast, Kind: KindAdmin, MatchRank: 1},
	}}

	places, err := NewPlaceService(store).Resolve(context.Background(), "Гомель", nil, nil, 0)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(places) != 2 {
		t.Fatalf("ожидали 2 места, получили %d", len(places))
	}
	if places[0].Match != PlaceMatchExact {
		t.Fatalf("точное совпадение должно идти как exact, получили %q", places[0].Match)
	}
	if places[1].Match != PlaceMatchPrefix {
		t.Fatalf("префиксное совпадение должно идти как prefix, получили %q", places[1].Match)
	}
	if len(places[0].Parents) != 1 || places[0].Parents[0].Level != LevelOblast {
		t.Fatalf("предки места не разобраны: %+v", places[0].Parents)
	}
	if store.placesLimit != placesResultLimit {
		t.Fatalf("limit по умолчанию должен быть %d, получили %d", placesResultLimit, store.placesLimit)
	}
}

func TestPlacesDefaultLevelsAreAdminOnly(t *testing.T) {
	store := &fakeStore{}

	if _, err := NewPlaceService(store).Resolve(context.Background(), "гомель", nil, nil, 0); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	got := make(map[ZoneLevel]struct{}, len(store.placesLevels))
	for _, level := range store.placesLevels {
		got[level] = struct{}{}
	}
	want := []ZoneLevel{
		LevelCountry, LevelOblast, LevelRaion, LevelCity, LevelSettlement, LevelCityDistrict,
	}
	if len(got) != len(want) {
		t.Fatalf("уровней по умолчанию %d, ожидалось %d: %v", len(got), len(want), got)
	}
	for _, level := range want {
		if _, ok := got[level]; !ok {
			t.Fatalf("в уровнях по умолчанию нет %q", level)
		}
	}
}

func TestPlacesRejectsNonAdminLevel(t *testing.T) {
	_, err := NewPlaceService(&fakeStore{}).Resolve(
		context.Background(), "гомель", []ZoneLevel{LevelLanduse}, nil, 0,
	)
	if !errors.Is(err, ErrInvalidLevels) {
		t.Fatalf("ожидали ErrInvalidLevels, получили %v", err)
	}
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("ошибка уровней должна маппиться в VALIDATION_ERROR через ErrInvalidQuery")
	}
}

func TestPlacesRejectsShortQuery(t *testing.T) {
	_, err := NewPlaceService(&fakeStore{}).Resolve(context.Background(), "г", nil, nil, 0)
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("ожидали ErrInvalidQuery, получили %v", err)
	}
}

func TestPlacesPassesNearAndLimit(t *testing.T) {
	store := &fakeStore{}
	near := &Near{Lat: 52.4, Lon: 31.0}

	if _, err := NewPlaceService(store).Resolve(context.Background(), "гомель", nil, near, 3); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if store.placesNear == nil || *store.placesNear != *near {
		t.Fatalf("near не передан в хранилище: %+v", store.placesNear)
	}
	if store.placesLimit != 3 {
		t.Fatalf("limit не передан: %d", store.placesLimit)
	}
}

func TestPlacesStoreErrorIsWrapped(t *testing.T) {
	store := &fakeStore{placesErr: errStore}

	_, err := NewPlaceService(store).Resolve(context.Background(), "гомель", nil, nil, 0)
	if !errors.Is(err, errStore) {
		t.Fatalf("ошибка хранилища должна оборачиваться, получили %v", err)
	}
}
