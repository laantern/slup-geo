# slup-geo

**Гео-апплаенс для продуктов на OpenStreetMap.** Один контейнер: PostgreSQL + PostGIS, импорт OSM,
поиск адресов и готовая карта для фронтенда — без внешних гео-API, ключей и лимитов.

[![build](https://github.com/laantern/slup-geo/actions/workflows/build.yml/badge.svg)](https://github.com/laantern/slup-geo/actions/workflows/build.yml)

Снаружи — образ, один volume и ENV. Внутри — два равноценных блока поверх общего движка данных:
**API для бэкенда** и **карта для фронтенда**. Архитектуры: `linux/amd64`, `linux/arm64`.

## Что решает

| Задача продукта | Блок | Ответ сервиса |
|---|---|---|
| Подсказать адрес при вводе | **API** | `GET /v1/suggest?q=Советская` — дома, улицы, районы |
| Понять, где находится точка | **API** | `GET /v1/point?lat&lon` — дом и зоны, готовая подпись |
| Показать границы зон и домов | **API** | `GET /v1/areas/{id}` — GeoJSON |
| Нарисовать карту пользователю | **Карта** | `/tiles/style.json` + PMTiles + шрифты — всё своё |
| Держать данные свежими | **Движок** | PBF → БД и тайлы: вручную, при старте или по cron |

## Быстрый старт

```yaml
services:
  geo:
    image: aliakseikarpenka/slup-geo:latest
    restart: unless-stopped
    stop_grace_period: 2m          # обновление/остановка успевают завершиться аккуратно
    read_only: true                # образ пишет только в /data и tmpfs
    tmpfs:
      - /tmp
      - /var/run/postgresql
    security_opt:
      - no-new-privileges:true
    cap_drop: [ALL]
    cap_add: [CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID, KILL]
    ports:
      - "8080:8080"   # только для локальных проверок и /example; в проде не публикуйте — в docker-сети http://geo:8080
    environment:
      # ОБЯЗАТЕЛЬНОЕ, если нет локального PBF
      PBF_URL: https://download.geofabrik.de/europe/belarus-latest.osm.pbf

      # НЕОБЯЗАТЕЛЬНЫЕ (значения — по умолчанию)
      # PBF_PATH: /data/osm/belarus-latest.osm.pbf   # локальный PBF: кэш/офлайн-импорт
      # UPDATE_ON_START: "false"                     # обновлять данные при каждом старте
      # UPDATE_SCHEDULE: "0 4 * * 1"                 # cron обновлений (пусто = выключено)
      # TZ: Europe/Minsk                             # таймзона контейнера (по умолчанию UTC)
      # TILES_ENABLED: "true"                        # собирать карту из PBF (tilemaker)
      # TILEMAKER_THREADS: "0"                       # потоков tilemaker (0 = авто)
      # ENABLE_EXAMPLE: "true"                       # страница-пример /example (в проде можно выключить)
      # IMPORT_PROCESSES: "4"                        # процессов osm2pgsql
      # DATA_DIR: /data                              # БД, PBF, тайлы, состояние
      # HTTP_ADDR: ":8080"
      # LOG_LEVEL: info                              # debug | info | warn | error
    volumes:
      - geo_data:/data

volumes:
  geo_data:
```

Полный пример с hardening — [deploy/compose.example.yml](deploy/compose.example.yml).

Первый запуск скачивает PBF, импортирует его и собирает тайлы — минуты (для Беларуси ~5–8 минут).
Пока идёт импорт, сервис ещё не слушает порт. Готовность — `{"status":"ok"}`:

```bash
curl http://localhost:8080/health
# {"status":"ok","schemaReady":true,"importedAt":"...","lastUpdate":{"state":"ok",...}}
```

Если данных ещё нет, `/health` честно отвечает `503 {"status":"starting"|"no_data"}` — healthcheck
не бывает зелёным при пустой базе. После старта откройте **http://localhost:8080/example** —
готовая страница с картой и поиском.

## Блок 1 — API: поиск и гео-данные

Для вашего бэкенда: подсказки, локация точки, границы. Вызывается по внутренней сети
(`http://geo:8080`); публичный контракт, auth, CORS и лимиты остаются на вашей стороне.
**Наружу порт публиковать не нужно** — это внутренний API.

| Метод и путь | Что отдаёт |
|---|---|
| `GET /v1/suggest?q` | До 10 подсказок: зоны точнее улицы → дома улицы → городские админ-зоны → зоны по имени. `q` — 2…128 символов |
| `GET /v1/places?q&levels&near&limit` | Административные зоны по имени: страна, область, район, город, село, район города — с уровнем, центром и цепочкой предков. Точное или префиксное совпадение по всем вариантам имени (ru/be), без улиц и домов. Для машинного разбора текста, а не автокомплита |
| `GET /v1/point?lat&lon` | Дом (≤5 м от контура) + зоны точки, подпись `text` |
| `GET /v1/areas/{id}?simplify=display\|none` | Границы зоны или контур дома (GeoJSON). `simplify` — только `display`/`none` |

```bash
curl 'http://localhost:8080/v1/suggest?q=Бородина'
curl 'http://localhost:8080/v1/point?lat=52.3955063&lon=30.9607992'
curl 'http://localhost:8080/v1/places?q=Гомель&levels=CITY,OBLAST&near=52.4,31.0'
```

```json
{
  "text": "улица Григория Денисенко, д. 22, Гомель",
  "zones": [
    { "id": "W664945556", "name": "улица Григория Денисенко, д. 22", "level": "HOUSE", "kind": "BUILDING", "areaM2": 1460 },
    { "id": "W-1", "name": "Железнодорожный район", "level": "CITY_DISTRICT", "kind": "ADMIN", "areaM2": 36777954 }
  ]
}
```

Особенности:

- `geometry` в `/v1/areas` — `Polygon`/`MultiPolygon` для зон, `Point` для адресов-нод (`N…`);
  для зданий (`W…`) — `Polygon`.
- Ошибки — Problem Details, машинный код в `type`: `VALIDATION_ERROR`, `NOT_FOUND`,
  `INTERNAL_SERVER_ERROR`. Полная спецификация — [openapi.yaml](openapi.yaml).
- Таймауты запросов к БД ограничены (15 с), у сервера — общие HTTP-таймауты.

## Блок 2 — Карта: всё для фронтенда

Равноценный API блок: чтобы нарисовать карту, внешние сервисы не нужны — сервис отдаёт данные,
стиль и шрифты, а рисует браузер (MapLibre GL JS + плагин pmtiles).

| Что | URL | Формат |
|---|---|---|
| Стиль (OSM Bright под схему OpenMapTiles) | `/tiles/style.json` | MapLibre Style JSON |
| Данные карты (версионные, `immutable`) | `/tiles/basemap-*.pmtiles` | PMTiles (внутри MVT) |
| Стабильный адрес актуального архива | `/tiles/basemap.pmtiles` | PMTiles |
| Подписи (глифы Noto) | `/tiles/fonts/...` | pbf |
| Вендорные библиотеки (MapLibre ESM, pmtiles) | `/tiles/vendor/...` | js/css |
| Готовая страница-пример | `/example` | HTML |

Подключение — две строки:

```js
maplibregl.addProtocol('pmtiles', new pmtiles.Protocol().tile);
const map = new maplibregl.Map({ container: 'map', style: '/tiles/style.json' });
```

- Пути в стиле абсолютные (`/tiles/...`): работает за любым доменом, nginx и CDN **без настроек**.
  При проксировании **под подпутём** (`/geo/tiles/...`) поправьте пути в `style.json` или отдавайте
  сервис в корне.
- Подписи — на русском (`name:ru`), при отсутствии — исходное имя из OSM.
- Без POI-иконок: базовый стиль статический; иконки можно добавить своим спрайтом с абсолютным URL.
- Атрибуция обязательна: `© OpenMapTiles · © OpenStreetMap contributors`.
- Библиотеки вендорные, без CDN: берите их из `/tiles/vendor/` (доступны и при `ENABLE_EXAMPLE=false`).
- Выключается: `TILES_ENABLED=false` (API продолжает работать), страница — `ENABLE_EXAMPLE=false`.

## Блок 3 — Движок данных

```
[OSM PBF] → osm2pgsql (staging) → atomic swap → PostgreSQL+PostGIS → geo.* → поисковый API
          ↘ tilemaker → basemap-*.pmtiles → /tiles/* → карта на фронте
```

**`slup-geo update`** (вручную, при старте `UPDATE_ON_START=true` или по cron `UPDATE_SCHEDULE`):

1. скачивание PBF (условный `If-Modified-Since`, ретраи; при сбое сети — работа на локальном кэше),
   проверка заголовка PBF до импорта;
2. `tilemaker` собирает тайлы из того же PBF во временный файл;
3. `osm2pgsql` импортирует PBF в **staging-таблицы** `planet_osm_next_*` — рабочие данные и API
   не трогаются;
4. представления `geo.zones/streets/addresses/names` собираются заранее под временными именами
   `geo.*_next` — вне транзакции, поэтому читатели API не блокируются;
5. короткая транзакция заменяет рабочие таблицы и матвью (только `DROP`/`RENAME` метаданных):
   блокировка читателей — доли секунды, при любой ошибке транзакция откатывается и работающие
   данные остаются на месте; версия схемы (`geo.meta`) записывается только после успешной замены;
6. публикация тайлов (`basemap-<время>.pmtiles` + `tiles.json`) и маркеров состояния
   (`state.json`, `status.json`) — атомарно (temp + fsync + rename). Предыдущая версия тайлов
   хранится до следующего обновления: открытые карты и CDN не получают 404, а по `ETag`
   клиент pmtiles замечает смену архива за алиасом `basemap.pmtiles`.

Сбой обновления (битый PBF, кончился диск, OOM) не оставляет сервис без данных: старые таблицы
и тайлы продолжают работать, ошибка видна в `/status` и в логах. Во время импорта API отвечает
на прежних данных; финальное переключение — короткая пауза (обычно меньше секунды).

**Ориентиры** для Беларуси (PBF 334 МБ): БД ~4.2 ГБ, тайлы ~380 МБ, сборка тайлов ~40 с на 16
ядрах. На время обновления нужно **~2× места под БД** (старые и staging-таблицы сосуществуют)
и до трёх файлов тайлов (предыдущий, текущий и собираемый).
**Данные** — один volume `geo_data`: БД, PBF-кэш, тайлы, состояние; пересоздание контейнера данные
не теряет.

Ручное обновление в контейнере:

```bash
docker compose exec -u slup geo slup-geo update
```

Расписание — 5-полевой cron (`minute hour day month weekday`), время локальное для контейнера
(по умолчанию UTC; задайте `TZ`, например `TZ=Europe/Minsk`). Обновления по расписанию выполняет
отдельный процесс `slup-geo schedule` с правами `update` (роль `geo_owner`): `serve` работает
ролью `geo_reader` и данные изменять не может. В контейнере его запускает entrypoint; при
внешней БД без нашего entrypoint запустите `slup-geo schedule` рядом с `serve`. Невалидное
расписание не роняет сервис — пишется ошибка, планировщик завершается.

### Зависимости и лицензии

| Компонент | Роль | Ссылка | Лицензия |
|---|---|---|---|
| OpenStreetMap (PBF) | данные | [openstreetmap.org](https://www.openstreetmap.org/) | ODbL 1.0 (атрибуция обязательна) |
| PostgreSQL + PostGIS | БД и пространственные функции | [postgresql.org](https://www.postgresql.org/), [postgis.net](https://postgis.net/) | PostgreSQL License / GPL-2+ |
| osm2pgsql | импорт PBF в БД | [osm2pgsql.org](https://osm2pgsql.org/) | GPL-2+ |
| tilemaker | сборка векторных тайлов | [github.com/systemed/tilemaker](https://github.com/systemed/tilemaker) | FTWPL; вшитые библиотеки — MIT/BSD/ISC/Apache-2.0/BSL-1.0 |
| OpenMapTiles (схема и профиль) | имена слоёв, конфиг tilemaker | [openmaptiles.org/schema](https://openmaptiles.org/schema/) | код BSD-3-Clause, схема/дизайн CC-BY 4.0 (атрибуция обязательна) |
| PMTiles | формат архива тайлов | [github.com/protomaps/PMTiles](https://github.com/protomaps/PMTiles) | спецификация — CC0/public domain, реализации — BSD-3 |
| OSM Bright | стиль карты | [github.com/openmaptiles/osm-bright-gl-style](https://github.com/openmaptiles/osm-bright-gl-style) | код BSD-3, дизайн CC-BY 4.0 |
| Noto (глифы) | шрифты подписей | [notofonts.github.io](https://notofonts.github.io/) (глифы — [OpenFreeMap](https://openfreemap.org)) | SIL OFL 1.1 |
| MapLibre GL JS 6 + pmtiles JS | отрисовка на фронте | [maplibre.org](https://maplibre.org/) | BSD-3-Clause |
| pgx, robfig/cron (Go) | драйвер БД, cron | [github.com/jackc/pgx](https://github.com/jackc/pgx), [github.com/robfig/cron](https://github.com/robfig/cron) | MIT |

Полный список с версиями и текстами — [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md). В образе
тексты лицензий лежат в `/usr/share/doc/slup-geo/` (собственный `LICENSE`, сводка, лицензии
Go-модулей, точные версии пакетов Debian/PGDG), `/usr/share/doc/tilemaker/` и
`/usr/share/doc/<пакет>/copyright`.

**Данные и атрибуция.** Тайлы (`*.pmtiles`) и ответы `/v1/*` производны от OpenStreetMap и
распространяются на условиях ODbL 1.0. Карта обязана показывать
`© OpenMapTiles · © OpenStreetMap contributors`; если вы показываете пользователям адреса и зоны
из `/v1/*` без карты (например, подсказки адреса), укажите `© OpenStreetMap contributors` рядом
с ними или на доступной странице с источниками.

## Наблюдаемость

| Ручка | Что показывает |
|---|---|
| `GET /health` | `ok` (данные готовы) / `starting` / `no_data` / `unavailable` + `importedAt`, `lastUpdate` |
| `GET /status` | версия, `schemaReady`, данные (`state.json`), последнее обновление (`status.json`) |

Обе ручки — внутренние: в `/status` видны пути данных и текст последней ошибки обновления
(учётные данные в URL маскируются). Наружу их публиковать не нужно.

Логи — stdout контейнера: `serve`/`update` пишут этапы обновления; HTTP-запросы — access-лог
(метод, путь, статус, длительность; query не логируется — там бывают адреса). `LOG_LEVEL=debug`
добавляет healthcheck/тайлы.

## Конфигурация

| Переменная | По умолчанию | Описание |
|---|---|---|
| `PBF_URL` | не задан | Откуда скачивать OSM PBF (только `https://`; `http` — для локальных зеркал). Пусто — использовать только локальный `PBF_PATH` |
| `PBF_PATH` | `$DATA_DIR/osm/belarus-latest.osm.pbf` | Локальный файл PBF (кэш загрузки, офлайн-импорт) |
| `UPDATE_ON_START` | `false` | Обновлять данные при каждом старте контейнера (`1/true/yes/on`) |
| `UPDATE_SCHEDULE` | пусто (выключено) | 5-полевой cron обновлений, например `0 4 * * 1`; время локальное (`TZ`, по умолчанию UTC). Выполняется процессом `slup-geo schedule` с правами `update` |
| `TILES_ENABLED` | `true` | Собирать карту из PBF (tilemaker) |
| `TILEMAKER_THREADS` | `0` (авто) | Потоков tilemaker при сборке тайлов (0–256) |
| `TILEMAKER_CONFIG` / `TILEMAKER_PROCESS` | профиль OpenMapTiles из образа | Пути к конфигу слоёв и Lua-профилю |
| `ENABLE_EXAMPLE` | `true` | Отдавать страницу-пример `/example` (в проде можно выключить) |
| `WEB_DIR` | `/usr/local/share/slup-geo` | Каталог веб-ассетов (стиль, глифы, вендорные библиотеки) |
| `IMPORT_PROCESSES` | число CPU | Процессов `osm2pgsql` при импорте (1–256) |
| `SHUTDOWN_TIMEOUT_SECONDS` | `15` | Сколько ждать аккуратной остановки HTTP-сервера (1–3600) |
| `DATA_DIR` | `/data` | Корень данных: БД, PBF, тайлы, состояние |
| `HTTP_ADDR` | `:8080` | Адрес API |
| `DATABASE_URL` / `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`, `PGDATABASE` | встроенная БД | Подключение к PostgreSQL. При `DATABASE_URL` апплаенс не управляет ролями — создайте расширения `postgis`, `hstore`, `pg_trgm` заранее |
| `POSTGRES_DB`, `POSTGRES_USER`, `POSTGRES_PASSWORD` | `geo_db`, `geo_user`, генерируется | Параметры встроенной БД (пароль хранится в volume) |
| `TZ` | UTC | Таймзона контейнера (влияет на cron) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |

Невалидные числовые значения — ошибка при старте с понятным сообщением (без тихих дефолтов).

## Развёртывание за nginx

Публично — только тайлы и, при желании, `/example`; API остаётся во внутренней сети:

```nginx
location /tiles/ {
    proxy_pass http://geo:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
# при необходимости:
# location /example { proxy_pass http://geo:8080; }
```

Для защиты внутреннего API от злоупотреблений, если он всё же доступен извне, используйте
`limit_req` на `/v1/` и/или network policy — сервис не содержит встроенного rate-limit
(за обратным прокси все запросы идут с одного IP, что делает его бессмысленным).

## Обновление и совместимость

- Образ тегируется `vX.Y.Z` и `latest`; в продакшене пиньте версию/дижест, а не `latest`.
- Версия схемы данных (`geo.meta.schema_version`) проверяется при старте: несовпадение —
  предупреждение в логе, лечится `slup-geo update`.
- Изменения по версиям — [CHANGELOG.md](CHANGELOG.md). В `v0.1.1` удалены неиспользуемые
  ENV (`TILES_URL`, `TILES_BBOX`, `TILES_MAXZOOM`) и корневой compose-файл.
- Образ унаследовал от `postgres` объявления `EXPOSE 5432` и `VOLUME /var/lib/postgresql/data`.
  PostgreSQL слушает только `127.0.0.1` (порт 5432 недоступен извне), данные — в `/data/pgdata`;
  docker создаёт пустой анонимный volume, который удаляется вместе с контейнером (`docker rm -v`).

## FAQ

- **Чем отличается от Nominatim/Photon/Pelias?** Один контейнер вместо стека; поиск заточен под
  «улица → дома» (префиксы, опечатки, «14 Полесская» = «Полесская 14»), локация точки с иерархией
  зон и карта (PMTiles + стиль + шрифты) в той же коробке. Nominatim — полноценный геокодер
  с другими задачами (POI, структурированные запросы).
- **Работает офлайн?** Да: положите PBF в volume и не задавайте `PBF_URL`; библиотеки вендорные,
  CDN не нужны.
- **Можно ли другой регион?** Да, любой PBF OSM: укажите свой `PBF_URL`/`PBF_PATH`.
- **Нужны ли бэкапы?** Нет: данные воспроизводимы из PBF; храните только volume (кэш ускоряет
  перезапуск).
- **Есть ли ключи и лимиты?** Нет внешних сервисов — ключи не нужны; лимиты — ваша зона
  ответственности (прокси/сеть).
- **Что с лицензиями?** Код slup-geo — MIT; образ — агрегат с компонентами под GPL-2+ (PostGIS,
  osm2pgsql) и другими лицензиями; данные OSM и тайлы — ODbL; обязательна атрибуция
  `© OpenMapTiles · © OpenStreetMap contributors` (см. [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md)).

## Разработка

```bash
go build ./...
go vet ./...
go test ./...
```

Локальная сборка образа (для проверок и e2e):

```bash
docker build -t aliakseikarpenka/slup-geo:dev .
```

- `scripts/e2e.ps1` — полный e2e на реальном PBF (импорт, эталонные кейсы, тайлы, персистентность).
- `scripts/smoke.sh` — быстрая проверка запущенного сервиса.
- `scripts/debug-point.sql` — отладка локации точки прямо в psql.
- `deploy/compose.example.yml` — пример compose с hardening.

Структура: `cmd/slup-geo` (CLI `serve`/`update`/`schedule`/`version`), `internal/api` (HTTP, тайлы, `/example`),
`internal/geo` (модели, SQL, логика поиска), `internal/update` (PBF, osm2pgsql, tilemaker),
`internal/schema` (SQL-схема), `tiles/tilemaker` (профиль), `tiles/web` (стиль, шрифты, вендорные
библиотеки, пример), `docker/` (entrypoint).

## CI/CD

- Pull request и push в `master`: `go build` / `go vet` / `go test` / `govulncheck`; SQL-схема
  проверяется на живом PostGIS.
- Push в `master`: автотег (patch-бамп от последнего `v*`) и публикация образа в Docker Hub
  (`linux/amd64`, `linux/arm64`) с SBOM и provenance: `aliakseikarpenka/slup-geo:<версия>` и `:latest`.
- Зависимости, базовые образы и Actions обновляются вручную.

## Лицензия

[MIT](LICENSE) © Aleksei Karpenko — код slup-geo. Сторонние компоненты образа — под своими
лицензиями (см. [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md)). Атрибуция карты:
`© OpenMapTiles · © OpenStreetMap contributors`.
