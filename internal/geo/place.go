package geo

import (
	"context"
	"fmt"
	"unicode/utf8"
)

// Ошибки поиска места.
var (
	// ErrInvalidLevels — запрошен уровень, который не является административной зоной.
	ErrInvalidLevels = fmt.Errorf("некорректные уровни зон: %w", ErrInvalidQuery)
)

// adminPlaceLevels — административные уровни: единственное, что ищет `/v1/places`.
// Улицы, дома и LANDUSE сюда не входят: для них есть `/v1/suggest`.
var adminPlaceLevels = []ZoneLevel{
	LevelCountry, LevelOblast, LevelRaion, LevelCity, LevelSettlement, LevelCityDistrict,
}

// placesResultLimit — сколько мест отдаём: больше вызывающему не нужно, он берёт лидера.
const placesResultLimit = 10

// PlaceMatchKind — как совпало имя: точно или по префиксу.
type PlaceMatchKind string

const (
	PlaceMatchExact  PlaceMatchKind = "exact"
	PlaceMatchPrefix PlaceMatchKind = "prefix"
)

// Near — точка контекста для ранжирования (пользователь рядом с ней).
type Near struct {
	Lat float64
	Lon float64
}

// PlaceParent — административная зона, накрывающая место: страна, область, район, город.
type PlaceParent struct {
	ID    string
	Name  string
	Level ZoneLevel
}

// Place — административная зона, найденная по строке.
type Place struct {
	ID      string
	Name    string
	Level   ZoneLevel
	Kind    ZoneKind
	AreaM2  int64
	Lat     float64
	Lon     float64
	Match   PlaceMatchKind
	Parents []PlaceParent
}

// PlaceRow — строка хранилища: совпадение без разбора в термины use case.
type PlaceRow struct {
	ID        string
	Name      string
	Level     ZoneLevel
	Kind      ZoneKind
	AreaM2    int64
	Lat       float64
	Lon       float64
	MatchRank int
	Parents   []PlaceParent
}

// PlaceStore — поиск административных зон по нормализованному имени.
type PlaceStore interface {
	// Places ищет зоны по точному имени или префиксу, нечёткого поиска нет.
	Places(ctx context.Context, nameNorm string, levels []ZoneLevel, near *Near, limit int) ([]PlaceRow, error)
}

// PlaceService — разрешение места из свободного текста для машинного использования.
type PlaceService struct {
	store PlaceStore
}

// NewPlaceService собирает сервис поиска места.
func NewPlaceService(store PlaceStore) *PlaceService {
	return &PlaceService{store: store}
}

// Resolve находит административные зоны по строке.
//
// Уровни: по умолчанию все административные; запрошенный неадминистративный уровень — ошибка,
// а не тихий пропуск. near сдвигает выдачу к контексту пользователя, когда название повторяется.
func (s *PlaceService) Resolve(
	ctx context.Context,
	raw string,
	levels []ZoneLevel,
	near *Near,
	limit int,
) ([]Place, error) {
	if utf8.RuneCountInString(raw) > maxQueryLength {
		return nil, ErrInvalidQuery
	}
	nameNorm := Canon(raw)
	if utf8.RuneCountInString(nameNorm) < minQueryLength {
		return nil, ErrInvalidQuery
	}

	resolved, err := resolvePlaceLevels(levels)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > placesResultLimit {
		limit = placesResultLimit
	}

	rows, err := s.store.Places(ctx, nameNorm, resolved, near, limit)
	if err != nil {
		return nil, fmt.Errorf("поиск места: %w", err)
	}

	places := make([]Place, 0, len(rows))
	for _, row := range rows {
		places = append(places, Place{
			ID:      row.ID,
			Name:    row.Name,
			Level:   row.Level,
			Kind:    row.Kind,
			AreaM2:  row.AreaM2,
			Lat:     row.Lat,
			Lon:     row.Lon,
			Match:   placeMatchKind(row.MatchRank),
			Parents: row.Parents,
		})
	}
	return places, nil
}

// resolvePlaceLevels оставляет административные уровни: пустой список — все, чужой — ошибка.
func resolvePlaceLevels(levels []ZoneLevel) ([]ZoneLevel, error) {
	if len(levels) == 0 {
		return adminPlaceLevels, nil
	}
	allowed := make(map[ZoneLevel]struct{}, len(adminPlaceLevels))
	for _, level := range adminPlaceLevels {
		allowed[level] = struct{}{}
	}

	resolved := make([]ZoneLevel, 0, len(levels))
	for _, level := range levels {
		if _, ok := allowed[level]; !ok {
			return nil, ErrInvalidLevels
		}
		resolved = append(resolved, level)
	}
	return resolved, nil
}

func placeMatchKind(rank int) PlaceMatchKind {
	if rank >= 2 {
		return PlaceMatchExact
	}
	return PlaceMatchPrefix
}

// AdminPlaceLevels возвращает уровни, которые ищет `/v1/places` (для HTTP-слоя и документации).
func AdminPlaceLevels() []ZoneLevel {
	return append([]ZoneLevel(nil), adminPlaceLevels...)
}
