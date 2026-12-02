package geo

import (
	"context"
	"encoding/json"
	"math"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore — реализация всех портов хранилища поверх PostgreSQL/PostGIS.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore создаёт хранилище.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

// Ping проверяет соединение с БД (используется /health).
func (s *PGStore) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// SchemaReady проверяет, что представления geo собраны: без них API отвечать не может.
func (s *PGStore) SchemaReady(ctx context.Context) (bool, error) {
	var ready bool
	err := s.pool.QueryRow(ctx, `
		SELECT to_regclass('geo.zones') IS NOT NULL
		   AND to_regclass('geo.names') IS NOT NULL
		   AND to_regclass('geo.addresses') IS NOT NULL
		   AND to_regclass('geo.streets') IS NOT NULL`).Scan(&ready)
	return ready, err
}

// SchemaVersion возвращает версию схемы данных из geo.meta (0 — метаданных нет).
func (s *PGStore) SchemaVersion(ctx context.Context) (int, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass('geo.meta') IS NOT NULL`).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}

	var value string
	err := s.pool.QueryRow(ctx, `SELECT value FROM geo.meta WHERE key = 'schema_version'`).Scan(&value)
	if err == pgx.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(value)
}

// NearestHouse ищет дом в пределах 5 м от контура (точка внутри контура — расстояние 0).
func (s *PGStore) NearestHouse(ctx context.Context, lat, lon float64) (*House, error) {
	row := s.pool.QueryRow(ctx, nearestHouseSQL, pgx.NamedArgs{"lat": lat, "lon": lon})

	var (
		id          string
		housenumber *string
		street      *string
		areaM2      float64
	)
	if err := row.Scan(&id, &housenumber, &street, &areaM2); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &House{ID: id, Housenumber: housenumber, Street: street, AreaM2: int64(math.Round(areaM2))}, nil
}

// ZonesAt возвращает покрывающие точку зоны по возрастанию площади.
func (s *PGStore) ZonesAt(ctx context.Context, lat, lon float64) ([]ZoneRow, error) {
	rows, err := s.pool.Query(ctx, zonesAtSQL, pgx.NamedArgs{"lat": lat, "lon": lon})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var zones []ZoneRow
	for rows.Next() {
		var (
			id     string
			name   *string
			level  string
			kind   string
			areaM2 float64
		)
		if err := rows.Scan(&id, &name, &level, &kind, &areaM2); err != nil {
			return nil, err
		}
		zoneName := id
		if name != nil {
			zoneName = *name
		}
		zones = append(zones, ZoneRow{
			ID:     id,
			Name:   zoneName,
			Level:  ZoneLevelFromOSM(level),
			Kind:   ZoneKindFromOSM(kind),
			AreaM2: int64(math.Round(areaM2)),
		})
	}
	return zones, rows.Err()
}

// Streets ищет улицы по нормализованному имени.
func (s *PGStore) Streets(ctx context.Context, nameNorm string, limit int) ([]StreetMatch, error) {
	rows, err := s.pool.Query(ctx, findStreetsSQL, pgx.NamedArgs{"nameNorm": nameNorm, "limit": limit})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var matches []StreetMatch
	for rows.Next() {
		var (
			osmID      int64
			label      string
			bestNorm   string
			matchRank  int
			similarity float64
			cityLabel  *string
			lat, lon   float64
		)
		if err := rows.Scan(&osmID, &label, &bestNorm, &matchRank, &similarity, &cityLabel, &lat, &lon); err != nil {
			return nil, err
		}
		matches = append(matches, StreetMatch{
			OSMID:      osmID,
			Label:      label,
			NameNorm:   bestNorm,
			MatchRank:  matchRank,
			Similarity: similarity,
			CityLabel:  cityLabel,
			Lat:        lat,
			Lon:        lon,
		})
	}
	return matches, rows.Err()
}

// Areas ищет зоны по нормализованному имени.
func (s *PGStore) Areas(ctx context.Context, nameNorm string, limit int) ([]AreaMatch, error) {
	rows, err := s.pool.Query(ctx, findAreasSQL, pgx.NamedArgs{"nameNorm": nameNorm, "limit": limit})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var matches []AreaMatch
	for rows.Next() {
		var (
			id          string
			label       string
			level       string
			kind        string
			areaM2      float64
			matchRank   int
			similarity  float64
			parentLabel *string
			lat, lon    float64
		)
		if err := rows.Scan(&id, &label, &level, &kind, &areaM2, &matchRank, &similarity, &parentLabel, &lat, &lon); err != nil {
			return nil, err
		}
		matches = append(matches, AreaMatch{
			ID:         id,
			Name:       label,
			Level:      ZoneLevelFromOSM(level),
			Kind:       ZoneKindFromOSM(kind),
			AreaM2:     int64(math.Round(areaM2)),
			Subtitle:   parentLabel,
			MatchRank:  matchRank,
			Similarity: similarity,
			Lat:        lat,
			Lon:        lon,
		})
	}
	return matches, rows.Err()
}

// StreetHouses возвращает дома улицы (с фильтром по номеру, если он задан).
func (s *PGStore) StreetHouses(ctx context.Context, streetOSMID int64, housenumber *string, limit int) ([]HouseMatch, error) {
	sql := housesFirstSQL
	args := pgx.NamedArgs{"osmID": streetOSMID, "limit": limit}
	if housenumber != nil {
		sql = housesByNumberSQL
		args["housenumber"] = *housenumber
	}

	rows, err := s.pool.Query(ctx, sql, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var matches []HouseMatch
	for rows.Next() {
		var (
			id       string
			number   *string
			subtitle *string
			areaM2   float64
			lat, lon float64
		)
		if err := rows.Scan(&id, &number, &subtitle, &areaM2, &lat, &lon); err != nil {
			return nil, err
		}
		matches = append(matches, HouseMatch{
			ID:       id,
			Number:   number,
			Subtitle: subtitle,
			AreaM2:   int64(math.Round(areaM2)),
			Lat:      lat,
			Lon:      lon,
		})
	}
	return matches, rows.Err()
}

// FindArea ищет зону (geom_display для отрисовки) или дом (контур).
func (s *PGStore) FindArea(ctx context.Context, osmType string, osmID int64, exact bool) (*AreaRow, error) {
	row := s.pool.QueryRow(ctx, findAreaSQL, pgx.NamedArgs{"type": osmType, "osmID": osmID, "exact": exact})

	var (
		src     string
		id      string
		name    *string
		level   string
		kind    string
		areaM2  float64
		geojson *string
	)
	if err := row.Scan(&src, &id, &name, &level, &kind, &areaM2, &geojson); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}

	rowName := id
	if name != nil {
		rowName = *name
	}
	geometry := []byte("null")
	if geojson != nil {
		geometry = []byte(*geojson)
	}
	return &AreaRow{
		ID:       id,
		Name:     rowName,
		Level:    ZoneLevelFromOSM(level),
		Kind:     ZoneKindFromOSM(kind),
		AreaM2:   int64(math.Round(areaM2)),
		Geometry: geometry,
	}, nil
}

const nearestHouseSQL = `
SELECT a.osm_type || a.osm_id AS id,
       a.housenumber,
       COALESCE(s.label, a.street_be) AS street,
       round(ST_Area(a.geom::geography)) AS area_m2
FROM geo.addresses a
LEFT JOIN LATERAL (
    SELECT label FROM geo.streets st WHERE st.name_be = a.street_be LIMIT 1
) s ON true
WHERE ST_DWithin(a.geom, ST_SetSRID(ST_MakePoint(@lon, @lat), 4326), 0.0001)
  AND ST_Distance(a.geom::geography, ST_SetSRID(ST_MakePoint(@lon, @lat), 4326)::geography) <= 5
ORDER BY a.geom <-> ST_SetSRID(ST_MakePoint(@lon, @lat), 4326)
LIMIT 1`

const zonesAtSQL = `
SELECT z.osm_type || z.osm_id AS id,
       z.label AS name,
       z.level,
       z.kind,
       round(z.area_m2) AS area_m2
FROM geo.zones z
WHERE ST_Covers(z.geom, ST_SetSRID(ST_MakePoint(@lon, @lat), 4326))
ORDER BY z.area_m2
LIMIT 50`

const findStreetsSQL = `
WITH q AS (SELECT @nameNorm::text AS s),
matches AS (
  SELECT n.entity_id,
         MAX(CASE WHEN n.name_norm = q.s THEN 3 WHEN n.name_norm LIKE q.s || '%' THEN 2 ELSE 1 END) AS match_rank,
         MAX(similarity(n.name_norm, q.s)) AS sim,
         (ARRAY_AGG(n.name_norm ORDER BY (n.name_norm = q.s) DESC, (n.name_norm LIKE q.s || '%') DESC,
                    similarity(n.name_norm, q.s) DESC))[1] AS best_norm
  FROM geo.names n, q
  WHERE n.entity_kind = 'STREET'
    AND (n.name_norm = q.s OR n.name_norm LIKE q.s || '%' OR n.name_norm % q.s)
  GROUP BY n.entity_id
)
SELECT s.osm_id, s.label, m.best_norm, m.match_rank, m.sim,
       c.label AS city_label,
       ST_Y(ST_PointOnSurface(s.geom)) AS lat, ST_X(ST_PointOnSurface(s.geom)) AS lon
FROM matches m
JOIN geo.streets s ON ('W' || s.osm_id) = m.entity_id
LEFT JOIN LATERAL (
  SELECT z.label, z.area_m2 FROM geo.zones z
  WHERE z.level = 'CITY' AND ST_Covers(z.geom, ST_PointOnSurface(s.geom))
  ORDER BY z.area_m2 LIMIT 1
) c ON true
-- Порядок: точность → масштаб города → похожесть → площадь города → алфавит:
-- «Советская улица» Минска опережает «Советску улицу» посёлка.
ORDER BY m.match_rank DESC,
         CASE
           WHEN COALESCE(c.area_m2, 0) >= 50000000 THEN 3
           WHEN COALESCE(c.area_m2, 0) >= 5000000 THEN 2
           WHEN COALESCE(c.area_m2, 0) > 0 THEN 1
           ELSE 0
         END DESC,
         m.sim DESC,
         COALESCE(c.area_m2, 0) DESC,
         s.label,
         s.osm_id
LIMIT @limit`

const findAreasSQL = `
WITH q AS (SELECT @nameNorm::text AS s),
matches AS (
  SELECT n.entity_id,
         MAX(CASE WHEN n.name_norm = q.s THEN 3 WHEN n.name_norm LIKE q.s || '%' THEN 2 ELSE 1 END) AS match_rank,
         MAX(similarity(n.name_norm, q.s)) AS sim
  FROM geo.names n, q
  WHERE n.entity_kind = 'AREA'
    AND (n.name_norm = q.s OR n.name_norm LIKE q.s || '%' OR n.name_norm % q.s)
  GROUP BY n.entity_id
)
SELECT z.osm_type || z.osm_id AS id, z.label, z.level, z.kind, round(z.area_m2) AS area_m2,
       m.match_rank, m.sim,
       p.label AS parent_label,
       ST_Y(ST_PointOnSurface(z.geom)) AS lat, ST_X(ST_PointOnSurface(z.geom)) AS lon
FROM matches m
JOIN geo.zones z ON (z.osm_type || z.osm_id) = m.entity_id
LEFT JOIN LATERAL (
  SELECT z2.label FROM geo.zones z2
  WHERE z2.level IN ('OBLAST', 'RAION', 'CITY')
    AND z2.level <> z.level
    AND ST_Covers(z2.geom, ST_PointOnSurface(z.geom))
  ORDER BY z2.area_m2 LIMIT 1
) p ON true
-- Порядок: точность → масштаб места (район города выше селения даже при лучшей похожести
-- селения) → похожесть → алфавит и id для стабильности.
ORDER BY m.match_rank DESC,
         CASE z.level
           WHEN 'COUNTRY' THEN 6 WHEN 'OBLAST' THEN 5
           WHEN 'RAION' THEN 4 WHEN 'CITY' THEN 4
           WHEN 'CITY_DISTRICT' THEN 3
           WHEN 'SETTLEMENT' THEN 2
           WHEN 'NEIGHBOURHOOD' THEN 1 WHEN 'QUARTER' THEN 1
           ELSE 0
         END DESC,
         m.sim DESC,
         z.label,
         z.osm_type || z.osm_id
LIMIT @limit`

const housesSelectSQL = `
SELECT a.osm_type || a.osm_id AS id, a.housenumber,
       c.subtitle,
       round(ST_Area(a.geom::geography)) AS area_m2,
       ST_Y(a.point) AS lat, ST_X(a.point) AS lon
FROM geo.addresses a
LEFT JOIN LATERAL (
  SELECT string_agg(z.label, ', ' ORDER BY z.area_m2 DESC) AS subtitle
  FROM geo.zones z
  WHERE z.level IN ('CITY', 'CITY_DISTRICT') AND ST_Covers(z.geom, a.point)
) c ON true
JOIN geo.streets s ON s.osm_id = @osmID
WHERE a.street_be = s.name_be
  AND ST_DWithin(a.geom, s.geom, 0.02)`

const housesByNumberSQL = housesSelectSQL + `
  AND lower(a.housenumber) = @housenumber
ORDER BY (a.osm_type = 'W') DESC, length(a.housenumber), a.housenumber
LIMIT @limit`

const housesFirstSQL = housesSelectSQL + `
ORDER BY (a.osm_type = 'W') DESC, length(a.housenumber), a.housenumber
LIMIT @limit`

const findAreaSQL = `
SELECT 'ZONE' AS src,
       z.osm_type || z.osm_id AS id,
       z.label AS name,
       z.level,
       z.kind,
       round(z.area_m2) AS area_m2,
       ST_AsGeoJSON(CASE WHEN @exact THEN z.geom ELSE z.geom_display END) AS geojson
FROM geo.zones z
WHERE z.osm_type = @type AND z.osm_id = @osmID
UNION ALL
SELECT 'HOUSE',
       a.osm_type || a.osm_id,
       CASE
         WHEN a.housenumber IS NULL OR btrim(a.housenumber) = '' THEN COALESCE(s.label, a.street_be)
         WHEN s.label IS NOT NULL THEN s.label || ', д. ' || a.housenumber
         ELSE 'д. ' || a.housenumber
       END,
       'HOUSE',
       'BUILDING',
       round(ST_Area(a.geom::geography)),
       ST_AsGeoJSON(a.geom)
FROM geo.addresses a
LEFT JOIN LATERAL (
    SELECT label FROM geo.streets st WHERE st.name_be = a.street_be LIMIT 1
) s ON true
WHERE a.osm_type = @type AND a.osm_id = @osmID
LIMIT 1`

const findPlacesSQL = `
WITH matches AS (
  SELECT n.entity_id,
         MAX(CASE WHEN n.name_norm = @prefix::text THEN 2 ELSE 1 END) AS match_rank
  FROM geo.names n
  WHERE n.entity_kind = 'AREA'
    -- Префиксный диапазон по text_pattern_ops: параметры, а не LIKE с выражением,
    -- чтобы план не зависел от режима кеша (generic/custom) и всегда шёл по btree.
    AND n.name_norm ~>=~ @prefix::text
    AND n.name_norm ~<~ @prefixUpper::text
  GROUP BY n.entity_id
),
ranked AS (
  SELECT z.osm_type,
         z.osm_id,
         z.label,
         z.level,
         z.kind,
         z.area_m2,
         z.geom,
         m.match_rank,
         CASE z.level
           WHEN 'COUNTRY' THEN 6 WHEN 'OBLAST' THEN 5
           WHEN 'RAION' THEN 4 WHEN 'CITY' THEN 4
           WHEN 'CITY_DISTRICT' THEN 3
           WHEN 'SETTLEMENT' THEN 2
           ELSE 1
         END AS level_rank
  FROM matches m
  JOIN geo.zones z ON (z.osm_type || z.osm_id) = m.entity_id
  WHERE z.level = ANY(@levels::text[])
  -- Точное совпадение раньше префиксного, затем масштаб места, затем ближе к near, потом крупнее.
  ORDER BY m.match_rank DESC,
           level_rank DESC,
           CASE WHEN @lat::double precision IS NULL THEN 0
                ELSE ST_Distance(ST_PointOnSurface(z.geom)::geography,
                                 ST_SetSRID(ST_MakePoint(@lon::double precision, @lat::double precision), 4326)::geography)
           END,
           z.area_m2 DESC,
           z.label,
           z.osm_type || z.osm_id
  LIMIT @limit
)
SELECT r.osm_type || r.osm_id AS id,
       r.label,
       r.level,
       r.kind,
       round(r.area_m2) AS area_m2,
       r.match_rank,
       ST_Y(ST_PointOnSurface(r.geom)) AS lat,
       ST_X(ST_PointOnSurface(r.geom)) AS lon,
       COALESCE((
         SELECT json_agg(json_build_object('id', p.osm_type || p.osm_id, 'name', p.label, 'level', p.level)
                         ORDER BY CASE p.level
                                    WHEN 'COUNTRY' THEN 4 WHEN 'OBLAST' THEN 3
                                    WHEN 'RAION' THEN 2 WHEN 'CITY' THEN 1
                                    ELSE 0
                                  END DESC,
                                  p.area_m2 DESC, p.label)
         FROM geo.zones p
         WHERE (p.osm_type, p.osm_id) <> (r.osm_type, r.osm_id)
           AND ST_Covers(p.geom, ST_PointOnSurface(r.geom))
           -- Предки — только более крупные уровни для этого уровня: подразделы места
           -- в parents не попадают.
           AND p.level = ANY(
                 CASE r.level
                   WHEN 'OBLAST' THEN ARRAY['COUNTRY']
                   WHEN 'RAION' THEN ARRAY['OBLAST', 'COUNTRY']
                   WHEN 'CITY' THEN ARRAY['RAION', 'OBLAST', 'COUNTRY']
                   WHEN 'CITY_DISTRICT' THEN ARRAY['CITY', 'RAION', 'OBLAST', 'COUNTRY']
                   WHEN 'SETTLEMENT' THEN ARRAY['CITY', 'RAION', 'OBLAST', 'COUNTRY']
                   ELSE ARRAY[]::text[]
                 END::text[])
       ), '[]'::json) AS parents
FROM ranked r
ORDER BY r.match_rank DESC,
         r.level_rank DESC,
         CASE WHEN @lat::double precision IS NULL THEN 0
              ELSE ST_Distance(ST_PointOnSurface(r.geom)::geography,
                               ST_SetSRID(ST_MakePoint(@lon::double precision, @lat::double precision), 4326)::geography)
         END,
         r.area_m2 DESC,
         r.label,
         r.osm_type || r.osm_id`

// Places ищет административные зоны по точному имени или префиксу (geo.names + geo.zones).
func (s *PGStore) Places(
	ctx context.Context,
	nameNorm string,
	levels []ZoneLevel,
	near *Near,
	limit int,
) ([]PlaceRow, error) {
	args := pgx.NamedArgs{
		"prefix":      nameNorm,
		"prefixUpper": prefixUpperBound(nameNorm),
		"levels":      levelStrings(levels),
		"limit":       limit,
		"lat":         (*float64)(nil),
		"lon":         (*float64)(nil),
	}
	if near != nil {
		args["lat"] = near.Lat
		args["lon"] = near.Lon
	}

	rows, err := s.pool.Query(ctx, findPlacesSQL, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var places []PlaceRow
	for rows.Next() {
		var (
			row        PlaceRow
			level      string
			kind       string
			areaM2     float64
			parentsRaw []byte
		)
		if err := rows.Scan(
			&row.ID, &row.Name, &level, &kind, &areaM2, &row.MatchRank, &row.Lat, &row.Lon, &parentsRaw,
		); err != nil {
			return nil, err
		}
		row.Level = ZoneLevelFromOSM(level)
		row.Kind = ZoneKindFromOSM(kind)
		row.AreaM2 = int64(math.Round(areaM2))

		if len(parentsRaw) > 0 {
			var parents []placeParentJSON
			if err := json.Unmarshal(parentsRaw, &parents); err != nil {
				return nil, err
			}
			for _, parent := range parents {
				row.Parents = append(row.Parents, PlaceParent{
					ID:    parent.ID,
					Name:  parent.Name,
					Level: ZoneLevelFromOSM(parent.Level),
				})
			}
		}
		places = append(places, row)
	}
	return places, rows.Err()
}

// placeParentJSON — форма элемента массива parents в ответе SQL.
type placeParentJSON struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Level string `json:"level"`
}

// prefixUpperBound — верхняя граница префиксного диапазона для text_pattern_ops.
// U+10FFFF больше любого символа UTF-8 при побайтовом сравнении, поэтому все имена
// с этим префиксом попадают в [prefix, prefixUpper).
func prefixUpperBound(prefix string) string {
	return prefix + string(rune(0x10FFFF))
}

// levelStrings переводит уровни в строки для ANY(@levels::text[]).
func levelStrings(levels []ZoneLevel) []string {
	values := make([]string, 0, len(levels))
	for _, level := range levels {
		values = append(values, string(level))
	}
	return values
}
