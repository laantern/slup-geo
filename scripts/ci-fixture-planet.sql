-- Минимальные planet_osm_* таблицы с эталонными объектами для CI-проверки SQL-схемы geo.
-- Повторяет структуру, которую создаёт osm2pgsql --hstore-all --latlong (только нужные колонки).
DROP TABLE IF EXISTS planet_osm_point, planet_osm_line, planet_osm_polygon, planet_osm_roads CASCADE;

CREATE TABLE planet_osm_roads (
    osm_id  bigint,
    name    text,
    highway text,
    tags    hstore,
    way     geometry(Geometry, 4326)
);

CREATE TABLE planet_osm_polygon (
    osm_id   bigint,
    name     text,
    boundary text,
    landuse  text,
    tags     hstore,
    way      geometry(Geometry, 4326)
);

CREATE TABLE planet_osm_line (
    osm_id  bigint,
    name    text,
    highway text,
    tags    hstore,
    way     geometry(Geometry, 4326)
);

CREATE TABLE planet_osm_point (
    osm_id bigint,
    tags   hstore,
    way    geometry(Geometry, 4326)
);

-- osm2pgsql создаёт индексы на выходных таблицах — воспроизводим и проверяем их переименование.
CREATE INDEX planet_osm_point_way_idx ON planet_osm_point USING gist (way);
CREATE INDEX planet_osm_polygon_way_idx ON planet_osm_polygon USING gist (way);

-- Область с русским именем (проверяет name:ru в matview zones).
INSERT INTO planet_osm_polygon (osm_id, name, boundary, landuse, tags, way) VALUES
(1, 'Гомельская область', 'administrative', NULL,
 '"name:ru"=>"Гомельская область", "admin_level"=>"4"'::hstore,
 ST_GeomFromText('POLYGON((30.0 52.0, 31.5 52.0, 31.5 53.0, 30.0 53.0, 30.0 52.0))', 4326)),
-- Страна: проверяет, что у страны нет предков, а у города цепочка начинается с неё.
(4, 'Беларусь', 'administrative', NULL,
 '"name:ru"=>"Беларусь", "admin_level"=>"2"'::hstore,
 ST_GeomFromText('POLYGON((29.0 51.0, 32.0 51.0, 32.0 54.0, 29.0 54.0, 29.0 51.0))', 4326)),
-- Два одноимённых села в разных концах страны: проверяют ранжирование по near.
(5, 'Сосновка', NULL, NULL,
 '"place"=>"village", "name:ru"=>"Сосновка"'::hstore,
 ST_GeomFromText('POLYGON((29.10 51.10, 29.20 51.10, 29.20 51.20, 29.10 51.20, 29.10 51.10))', 4326)),
(6, 'Сосновка', NULL, NULL,
 '"place"=>"village", "name:ru"=>"Сосновка"'::hstore,
 ST_GeomFromText('POLYGON((31.70 53.70, 31.80 53.70, 31.80 53.80, 31.70 53.80, 31.70 53.70))', 4326)),
-- Город внутри области: проверяет /v1/places (точное совпадение, цепочка предков).
(3, 'Гомель', NULL, NULL,
 '"place"=>"city", "name:ru"=>"Гомель"'::hstore,
 ST_GeomFromText('POLYGON((31.10 52.70, 31.30 52.70, 31.30 52.90, 31.10 52.90, 31.10 52.70))', 4326)),
-- Дом-полигон с адресом.
(2, NULL, NULL, NULL,
 '"addr:housenumber"=>"2", "addr:street"=>"улица Бородина"'::hstore,
 ST_GeomFromText('POLYGON((30.9500 52.3900, 30.9510 52.3900, 30.9510 52.3910, 30.9500 52.3910, 30.9500 52.3900))', 4326));

-- Улица Бородина.
INSERT INTO planet_osm_line (osm_id, name, highway, tags, way) VALUES
(10, 'улица Бородина', 'residential', '"name:ru"=>"улица Бородина"'::hstore,
 ST_GeomFromText('LINESTRING(30.9400 52.3900, 30.9600 52.4000)', 4326)),
-- Улица только с белорусским именем (проверяет і/ў в нормализации и снятие «вуліца»).
(11, 'вуліца Міцкевіча', 'residential', ''::hstore,
 ST_GeomFromText('LINESTRING(30.9700 52.4100, 30.9800 52.4200)', 4326));

-- Адрес-нода (проверяет Point-геометрию в /v1/areas).
INSERT INTO planet_osm_point (osm_id, tags, way) VALUES
(20, '"addr:housenumber"=>"4", "addr:street"=>"улица Бородина"'::hstore,
 ST_GeomFromText('POINT(30.9550 52.3950)', 4326));
