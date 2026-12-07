//go:build integration

package geo

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/laantern/slup-geo/internal/db"
	"github.com/laantern/slup-geo/internal/schema"
)

// TestPGStoreIntegration проверяет SQL-схему geo и запросы PGStore на живом PostGIS:
// расширения → фикстура planet_osm_* → представления → use case'ы.
// Запуск: TEST_DATABASE_URL=... go test -tags=integration ./internal/geo/...
func TestPGStoreIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL не задан — интеграционный тест пропущен")
	}

	ctx := context.Background()

	extensions, err := schema.Extensions()
	if err != nil {
		t.Fatal(err)
	}
	views, err := schema.Views()
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("../../scripts/ci-fixture-planet.sql")
	if err != nil {
		t.Fatal(err)
	}

	if err := db.ExecScripts(ctx, dsn, extensions, string(fixture)); err != nil {
		t.Fatalf("подготовка БД: %v", err)
	}
	if err := db.ExecScripts(ctx, dsn, views...); err != nil {
		t.Fatalf("применение представлений: %v", err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := NewPGStore(pool)

	// Локация точки: дом-полигон в 0 м от контура + область.
	location, err := NewPointService(store).Get(ctx, 52.3905, 30.9505)
	if err != nil {
		t.Fatalf("point: %v", err)
	}
	if location.Text == nil || *location.Text != "улица Бородина, д. 2" {
		t.Fatalf("point text = %v, ожидался адрес дома", location.Text)
	}
	if len(location.Zones) == 0 || location.Zones[0].Level != LevelHouse {
		t.Fatalf("первой должна быть зона дома: %+v", location.Zones)
	}

	// Подсказки: дом по улице и области, дубликатов N/W нет.
	items, err := NewSuggestService(store).Suggest(ctx, "Бородина")
	if err != nil {
		t.Fatalf("suggest: %v", err)
	}
	houses := 0
	for _, item := range items {
		if item.Level == LevelHouse {
			houses++
			if item.Name != "улица Бородина, д. 2" && item.Name != "улица Бородина, д. 4" {
				t.Fatalf("неожиданный дом в подсказках: %+v", item)
			}
		}
	}
	if houses != 2 {
		t.Fatalf("домов в подсказках = %d, ожидалось 2 (W2 и N20)", houses)
	}

	// Границы: дом-нода отдаётся Point (контракт), зона — полигоном.
	area, err := NewAreaService(store).Get(ctx, "N20", false)
	if err != nil {
		t.Fatalf("areas N20: %v", err)
	}
	if !strings.HasPrefix(string(area.Geometry), `{"type":"Point"`) {
		t.Fatalf("геометрия N20 = %s, ожидался Point", area.Geometry)
	}
	if area.Name != "улица Бородина, д. 4" {
		t.Fatalf("имя дома N20 = %q, ожидался формат как в /point и /suggest", area.Name)
	}

	zone, err := NewAreaService(store).Get(ctx, "W1", false)
	if err != nil {
		t.Fatalf("areas W1: %v", err)
	}
	if !strings.HasPrefix(string(zone.Geometry), `{"type":"Polygon"`) {
		t.Fatalf("геометрия W1 = %s, ожидался Polygon", zone.Geometry)
	}

	// Белорусское имя: запрос без типового слова находится точным совпадением (і/ў не теряются,
	// «вуліца» снимается так же, как «улица»).
	streets, err := store.Streets(ctx, Canon("Міцкевіча"), 5)
	if err != nil {
		t.Fatalf("streets: %v", err)
	}
	if len(streets) == 0 || streets[0].Label != "вуліца Міцкевіча" || streets[0].MatchRank != 3 {
		t.Fatalf("поиск «Міцкевіча» = %+v, ожидалось точное совпадение с «вуліца Міцкевіча»", streets)
	}

	// Поиск места: точное совпадение города раньше префиксного совпадения области,
	// у города в предках — область.
	places, err := NewPlaceService(store).Resolve(ctx, "Гомель", nil, nil, 0)
	if err != nil {
		t.Fatalf("places: %v", err)
	}
	if len(places) < 2 {
		t.Fatalf("мест = %d, ожидалось не меньше 2 (город и область)", len(places))
	}
	if places[0].Name != "Гомель" || places[0].Match != PlaceMatchExact {
		t.Fatalf("первым должен быть город с точным совпадением: %+v", places[0])
	}
	if places[1].Name != "Гомельская область" || places[1].Match != PlaceMatchPrefix {
		t.Fatalf("второй — область по префиксу: %+v", places[1])
	}
	chain := make([]string, 0, len(places[0].Parents))
	for _, parent := range places[0].Parents {
		chain = append(chain, string(parent.Level)+":"+parent.Name)
	}
	wantChain := []string{"COUNTRY:Беларусь", "OBLAST:Гомельская область"}
	if strings.Join(chain, "|") != strings.Join(wantChain, "|") {
		t.Fatalf("цепочка предков города = %v, ожидалась %v", chain, wantChain)
	}

	// У страны предков нет: её собственные подразделы не должны попасть в parents.
	countries, err := NewPlaceService(store).Resolve(ctx, "Беларусь", []ZoneLevel{LevelCountry}, nil, 0)
	if err != nil {
		t.Fatalf("places country: %v", err)
	}
	if len(countries) != 1 || countries[0].Name != "Беларусь" {
		t.Fatalf("страна не найдена: %+v", countries)
	}
	if len(countries[0].Parents) != 0 {
		t.Fatalf("у страны не должно быть предков: %+v", countries[0].Parents)
	}

	// Одинаковые названия ранжируются по near: ближайшее село первым.
	nearA, err := NewPlaceService(store).Resolve(ctx, "Сосновка", nil, &Near{Lat: 51.15, Lon: 29.15}, 0)
	if err != nil {
		t.Fatalf("places near A: %v", err)
	}
	nearB, err := NewPlaceService(store).Resolve(ctx, "Сосновка", nil, &Near{Lat: 53.75, Lon: 31.75}, 0)
	if err != nil {
		t.Fatalf("places near B: %v", err)
	}
	if len(nearA) < 2 || len(nearB) < 2 {
		t.Fatalf("одноимённых сёл = %d и %d, ожидалось по два", len(nearA), len(nearB))
	}
	if nearA[0].ID == nearB[0].ID {
		t.Fatalf("near не влияет на порядок: %s и %s", nearA[0].ID, nearB[0].ID)
	}

	// limit ограничивает выдачу.
	limited, err := NewPlaceService(store).Resolve(ctx, "Сосновка", nil, nil, 1)
	if err != nil {
		t.Fatalf("places limit: %v", err)
	}
	if len(limited) != 1 {
		t.Fatalf("limit=1 вернул %d мест", len(limited))
	}

	// Неадминистративный уровень отсекается, а не тихо игнорируется.
	if _, err := NewPlaceService(store).Resolve(ctx, "Гомель", []ZoneLevel{LevelLanduse}, nil, 0); !errors.Is(err, ErrInvalidLevels) {
		t.Fatalf("ожидали ErrInvalidLevels, получили %v", err)
	}

	// Версия схемы записана представлениями.
	version, err := store.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("schema version: %v", err)
	}
	if version != schema.Version {
		t.Fatalf("schema version = %d, ожидалась %d", version, schema.Version)
	}
}
