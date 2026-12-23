# TripGo — trip-service

Сервис управления поездками (курс «Разработка микросервисов на Go», лабораторные работы 1–4):
HTTP API (OpenAPI) и gRPC API (`TripService` + `WatchTripPositions` streaming + health check + reflection),
PostgreSQL (`pgxpool` + `squirrel` + таблица `processed_commands`), контекстный менеджер транзакций,
многослойная архитектура с контролем зависимостей (`depguard`), фоновый опрос устаревших поездок
(сканер → ограниченная очередь → worker pool → gRPC-гейтвей Push Service),
публикация событий и обработка команд через Kafka/Redpanda (`franz-go`) с DLQ,
структурные логи (`slog`) и сквозная трассировка / метрики OpenTelemetry.

## Требования

- Go 1.26+ (`oapi-codegen`, `goose`, `mockgen`, `protoc-gen-go`, `protoc-gen-go-grpc` подключены в `go.mod`)
- `protoc` (`protobuf` compiler) для `make generate`
- `golangci-lint` v2 (`go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest`)
- [`tripgoctl`](https://github.com/course-go-autumn-2026) — поднимает PostgreSQL, стек observability (OTel Collector, Jaeger, Prometheus, Grafana), Push Service (gRPC) и Redpanda + Console
- `make`, `curl`, опционально `grpcurl` и `rpk` для ручной проверки

## Запуск из чистого клона

```bash
git clone git@github.com:aquamarine66/tripgo-course.git
cd tripgo-course
git checkout homework/04

# 1. Поднять окружение лабораторной 4 (PostgreSQL + Observability + Push Service + Redpanda)
tripgoctl cluster start          # один раз на машине
tripgoctl environment start      # создаёт актуальный .env с адресами БД, OTLP, Push gRPC и брокера
tripgoctl connect                # печатает адреса и ссылки на Jaeger / Grafana / Prometheus / Redpanda Console

# 2. Сгенерировать код, накатить миграции и запустить сервис
make generate
make migrate
make run
```

## Цели Makefile

| Цель | Что делает |
|---|---|
| `make generate` | генерирует OpenAPI (`internal/generated/api.gen.go`), protobuf/gRPC (`internal/generated/trip/v1`, `internal/generated/push/v1`) и моки `gomock` |
| `make migrate` | накатывает все миграции (`goose up`, включая `00005_create_processed_commands.sql`) |
| `make migrate-down` | откатывает последнюю миграцию (`goose down`) |
| `make migrate-status` | выводит статус миграций |
| `make run` | запускает сервис локально (`HTTP_ADDR` + `GRPC_ADDR` + Kafka consumer + worker pool) |
| `make build` | собирает бинарь в `bin/trip-service` |
| `make test` | запускает все unit-тесты с `-race` и выводит покрытие `internal/domain/...` и `internal/usecase/...` |
| `make test-integration` | запускает интеграционные тесты PostgreSQL и Redpanda (`-tags=integration -race -count=1`) |
| `make lint` | запускает `golangci-lint run ./...` с конфигом `.golangci.yml` |

## Переменные окружения

Все настройки считываются из переменных окружения (`.env` создаёт `tripgoctl environment start`, шаблон — `.env.example`).
При отсутствии обязательных переменных (`DATABASE_URL`, `PUSH_GRPC_ADDR`, `BROKER_BROKERS`) или невалидных параметрах сервис завершается при старте с ошибкой.

| Переменная | По умолчанию | Описание |
|---|---|---|
| `DATABASE_URL` | — (обязательна) | строка подключения к PostgreSQL |
| `HTTP_ADDR` | `:8080` | адрес HTTP-сервера |
| `GRPC_ADDR` | `:9091` | адрес gRPC-сервера |
| `LOG_LEVEL` | `info` | уровень логирования (`debug`, `info`, `warn`, `error`) |
| `SHUTDOWN_TIMEOUT` | `10s` | общий бюджет graceful shutdown |
| `HTTP_READ_TIMEOUT` | `5s` | `http.Server.ReadTimeout` |
| `HTTP_READ_HEADER_TIMEOUT` | `2s` | `http.Server.ReadHeaderTimeout` |
| `HTTP_WRITE_TIMEOUT` | `10s` | `http.Server.WriteTimeout` |
| `HTTP_IDLE_TIMEOUT` | `120s` | `http.Server.IdleTimeout` |
| `DATABASE_MAX_CONNS` | `10` | максимум соединений в пуле (`>= 1`) |
| `DATABASE_MIN_CONNS` | `2` | минимум соединений в пуле (`<= DATABASE_MAX_CONNS`) |
| `DATABASE_MAX_CONN_LIFETIME` | `30m` | максимальное время жизни соединения |
| `DATABASE_CONNECT_TIMEOUT` | `5s` | таймаут подключения и стартового `Ping` |
| `DATABASE_QUERY_TIMEOUT` | `3s` | таймаут каждого SQL-запроса и `/ready` |
| `OTEL_SERVICE_NAME` | `trip-service` | `service.name` ресурса OTel и поле `service` в логах |
| `OTEL_SERVICE_VERSION` | `0.4.0` | `service.version` ресурса OTel |
| `OTEL_RESOURCE_ATTRIBUTES` | `service.namespace=tripgo,deployment.environment=local` | атрибуты ресурса OTel |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | — | адрес OTLP-коллектора (если пусто — сетевой экспорт отключён) |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` | протокол экспорта (`http/protobuf` или `grpc`) |
| `OTEL_TRACES_SAMPLER` | `parentbased_always_on` | стратегия сэмплирования |
| `OTEL_TRACES_SAMPLER_ARG` | `1.0` | доля сэмплирования `[0, 1]` |
| `POSITION_CHECK_INTERVAL` | `30s` | период сканера устаревших поездок |
| `POSITION_STALE_AFTER` | `60s` | порог «молчания» поездки |
| `POSITION_WORKERS` | `4` | фиксированное число воркеров пула (`>= 1`) |
| `POSITION_QUEUE_SIZE` | `100` | ёмкость очереди задач (`>= 1`) |
| `PUSH_GRPC_ADDR` | — (обязательна) | gRPC-адрес Push Service (`tripgo.push.v1.PushService`) |
| `PUSH_REQUEST_TIMEOUT` | `1s` | таймаут одного вызова `SendPush` через `context.WithTimeout` |
| `BROKER_BROKERS` | — (обязательна) | список брокеров Kafka/Redpanda через запятую |
| `TRIP_EVENTS_TOPIC` | `trip.events.v1` | топик доменных событий сервиса |
| `TRIP_COMMANDS_TOPIC` | `trip.commands.v1` | входящий топик команд на создание поездки |
| `TRIP_COMMANDS_DLQ_TOPIC` | `trip.commands.v1.dlq` | топик необработанных сообщений (Dead Letter Queue) |
| `CONSUMER_GROUP` | `trip-service` | consumer-группа чтения `TRIP_COMMANDS_TOPIC` |

## gRPC API (`tripgo.trip.v1.TripService`)

gRPC-сервер поднимается на `GRPC_ADDR` параллельно с HTTP-сервером, переиспользуя те же usecase без дублирования бизнес-логики и с полной изоляцией proto-типов на границе `internal/grpc`.

### Список методов

| Метод | Тип | Назначение |
|---|---|---|
| `CreateTrip` | unary | создание новой поездки (общий `create.UseCase`) |
| `GetTrip` | unary | получение поездки по `trip_id` (`get.UseCase`) |
| `FinishTrip` | unary | завершение поездки, закрытие стримов и публикация `TripCompletedEvent` (`finish.UseCase`) |
| `AddPosition` | unary | сохранение координаты и рассылка активным подписчикам стрима (`addposition.UseCase`) |
| `ListPositions` | unary | получение маршрута с опциональной фильтрацией по `from`, `to` и `limit` (`listpositions.UseCase`) |
| `WatchTripPositions` | server-streaming | live-поток новых координат активной поездки (`internal/stream/positions.Hub`) |
| `grpc.health.v1.Health/Check` | unary | стандартный gRPC health check (`SERVING` при работе, `Shutdown()` при остановке) |
| `grpc.reflection.v1` | streaming | gRPC server reflection для `grpcurl` |

**Цепочка interceptor-ов и телеметрия:** `otelgrpc.NewServerHandler` (трейсы и W3C `TraceContext` без дублирующих встроенных метрик) → `MetricsUnary/Stream` (`rpc.server.duration` с атрибутами `rpc.method`, `rpc.grpc.status_code`) → `LoggingUnary/Stream` (итоговый `slog` с `trace_id`/`span_id`) → `RecoverUnary/Stream` (перехват паники с записью стектрейса в `slog` и ошибку спана).

**Стрим `WatchTripPositions` (доп. задание):** хранит per-trip каналы в `internal/stream/positions.Hub`. Новые координаты рассылаются неблокирующе сразу после коммита в `addposition.UseCase`. Если подписчик не успевает читать и его буфер заполняется, сервер отключает только этого медленного клиента, не тормозя запись координат и других подписчиков. При завершении поездки (`FinishTrip` → `CloseTrip`) и при остановке сервиса (`Hub.Close`) поток закрывается штатно, освобождая `GracefulStop`.

### Таблица маппинга ошибок

Единый маппинг для всего gRPC-слоя сосредоточен в `internal/grpc/domainerror/domainerror.go` (симметрично `internal/http/domainerror`).

| Доменная ошибка / случай | gRPC статус | HTTP статус |
|---|---|---|
| Ошибка валидации запроса (`*domaintrip.ValidationError`) | `INVALID_ARGUMENT` | `400` |
| `domaintrip.ErrTripNotFound` | `NOT_FOUND` | `404` |
| `domaintrip.ErrTripCompleted` | `FAILED_PRECONDITION` | `409` |
| `domaintrip.ErrDriverBusy` | `ALREADY_EXISTS` | `409` |
| Прочие / внутренние ошибки БД (без утечки деталей) | `INTERNAL` | `500` |

## Перевод Push Service на gRPC

- Интерфейс `pushClient` в `internal/worker/positions/contract.go`, `positions.Pool` и все `internal/usecase` остались без изменений.
- Реализация `internal/gateway/push/Client` переведена на `tripgo.push.v1.PushService/SendPush`: соединение `*grpc.ClientConn` создаётся один раз в `container.New` и переиспользуется, каждый вызов ограничивается `PUSH_REQUEST_TIMEOUT` через `context.WithTimeout`, а коды `UNAVAILABLE`, `DEADLINE_EXCEEDED` и `RESOURCE_EXHAUSTED` различаются через `push.StatusError`, логируются и попадают в метрику `rpc.client.duration`.
- HTTP-реализация гейтвея удалена (вся коммуникация с Push Service в ЛР4 идёт по gRPC; конфигурация упрощена до `PUSH_GRPC_ADDR`).

## События и команды в Kafka (Redpanda)

### Топики, ключи и заголовки

| Топик | Роль | Формат | Ключ | Заголовки |
|---|---|---|---|---|
| `trip.events.v1` | публикует сервис после `FinishTrip` | JSON (`TripCompletedEvent`) | `trip_id` | `event_type` (`trip.completed`), `event_id` (UUID, совпадает с телом), `content-type: application/json`, `traceparent` |
| `trip.commands.v1` | читает consumer-группа `trip-service` | JSON (`CreateTripCommand`) | `driver_id` | `content-type: application/json`, опционально `traceparent` |
| `trip.commands.v1.dlq` | необработанные команды | исходное тело `as-is` | исходный ключ | исходные заголовки + `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset`, `dlq.occurred_at`, `traceparent` |

**Склейка партиций:** в `trip.commands.v1` ключом выступает `driver_id`, чтобы команды по одному водителю попадали в одну партицию и не гонялись друг с другом на проверке активной поездки (`trips_active_driver_uniq`).

### Схема обработки команд и ошибок в Consumer

```mermaid
flowchart TD
    K["Kafka trip.commands.v1<br/>отдельный воркер на партицию"] --> DEC["JSON decode + валидация<br/>(неизвестные поля игнорируются)"]
    DEC -->|ошибка формата / полей| DLQ["Producer.WriteDLQ → trip.commands.v1.dlq<br/>+ лог Error + tripgo.commands.consumed{dlq}"]
    DEC -->|валидно| TX["PostgreSQL TxManager.Do:<br/>1) IsCommandProcessed(command_id)<br/>2) CreateTrip<br/>3) INSERT processed_commands ON CONFLICT DO NOTHING"]
    TX -->|повтор command_id| DUP["лог Info + tripgo.commands.consumed{duplicate}"]
    TX -->|ошибка домена / БД (без ретраев)| DLQ
    TX -->|успех| OK["лог Info + tripgo.commands.consumed{ok}"]
    OK --> COMMIT["CommitRecords (ручной коммит оффсета)"]
    DUP --> COMMIT
    DLQ -->|успешно записано в DLQ| COMMIT
    DLQ -->|брокер недоступен| RETRY_ERR["ошибка без коммита оффсета"]
```

- Автокоммит отключён (`kgo.DisableAutoCommit()`); оффсет коммитится вручную строго после успешной обработки или успешной записи в DLQ.
- Каждая назначенная партиция обслуживается отдельной последовательной горутиной (`OnPartitionsAssigned` / `OnPartitionsRevoked` / `OnPartitionsLost`): разные партиции не блокируют друг друга, порядок внутри партиции сохранён.
- При остановке сервиса consumer дорабатывает текущее in-flight сообщение, коммитит его оффсет и не берёт буферизованные следующие записи.
- В соответствии с упрощениями ЛР4 любая ошибка обработки (включая временный сбой БД или `ErrDriverBusy`) без ретраев уводит сообщение в DLQ и коммитит оффсет, чтобы не стопорить партицию.

### Где может потеряться событие (честное ограничение до ЛР5)

Публикация `TripCompletedEvent` выполняется **после коммита** транзакции `FinishTrip` в PostgreSQL (классическая проблема dual-write):

1. Транзакция в PostgreSQL уже зафиксировала `status = 'completed'`, `finished_at` и запись в `trip_status_history`.
2. После этого `finish.UseCase` вызывает `kafkaProducer.PublishTripCompleted`.
3. Если в этот момент брокер недоступен, сеть моргнула или процесс упал между шагами 1 и 2 — поездка остаётся завершённой (клиент получает успешный ответ, откат невозможен), а событие в `trip.events.v1` **теряется навсегда**. Ошибка видна в логе (`level=ERROR`) и метрике `tripgo.events.published{event_type="trip.completed", result="error"}`.

Надёжно это закрывается паттерном **Transactional Outbox** (запись события в таблицу `outbox` в той же транзакции PostgreSQL + фоновый ретранслятор), что планируется в ЛР5.

## Опрос устаревших поездок (ЛР3 + ЛР4)

- Сканер (`POSITION_CHECK_INTERVAL`, `POSITION_STALE_AFTER`), дедупликация в `pending map[uuid.UUID]uint64`, ограниченная очередь `POSITION_QUEUE_SIZE` с non-blocking drop при переполнении и пул из `POSITION_WORKERS` горутин сохранены из ЛР3.
- Исходящий вызов Push Service в воркерах выполняется по gRPC (`SendPush`) с сохранением span links от `positions.scan` к `positions.request`.
- При получении новой координаты (`AddPosition`) одновременно отменяется ожидающая задача в `posPool` и рассылается событие подписчикам `WatchTripPositions`.

## Порядок Graceful Shutdown

При `SIGINT` / `SIGTERM` компоненты останавливаются в строго определённой последовательности (`internal/container/container.go`):

1. `healthSrv.Shutdown()` + `posHub.Close()` — закрываются активные gRPC-стримы `WatchTripPositions`, чтобы не блокировать остановку gRPC-сервера.
2. `httpSrv.Shutdown(shutdownCtx)` и `grpcSrv.GracefulStop()` (с fallback на `Stop()` по таймауту) — перестаём принимать новые запросы и ждём текущие unary-вызовы.
3. `cancelConsumer()` — останавливается polling Kafka, активные воркеры партиций завершают и коммитят текущее сообщение.
4. `posPool.StopScanner()` и `posPool.WaitWorkers(shutdownCtx)` — доработка очереди опроса.
5. `pushClient.Close()` и `kafkaProducer.Close()` — закрываются исходящие соединения.
6. `providers.Shutdown(flushCtx)` (отдельный бюджет `2s`) — сбрасываются оставшиеся спаны и метрики OTel.
7. `pool.Close()` — закрывается пул подключений к PostgreSQL.

## Проверка работы руками

```bash
# 1. Тесты и линтер
make lint
make test
make test-integration

# 2. Создать и посмотреть поездку через gRPC
grpcurl -plaintext localhost:9091 list
TRIP_ID=$(grpcurl -plaintext -d '{
  "user_id":"5cb72c04-7650-45c9-a79b-bcdba0631e0c",
  "driver_id":"8860b315-ec86-42eb-a17c-7c163d721ff5",
  "start_point":{"latitude":59.9398,"longitude":30.3146},
  "end_point":{"latitude":59.9290,"longitude":30.3626},
  "price":1450
}' localhost:9091 tripgo.trip.v1.TripService/CreateTrip | jq -r .id)

grpcurl -plaintext -d "{\"trip_id\":\"$TRIP_ID\"}" localhost:9091 tripgo.trip.v1.TripService/GetTrip
curl -sS "http://localhost:8080/api/v1/trips/$TRIP_ID" | jq

# 3. Завершить поездку и прочитать событие из Kafka
curl -sS -X POST "http://localhost:8080/api/v1/trips/$TRIP_ID/finish" | jq
rpk topic consume trip.events.v1 --num 1 --brokers "$BROKER_BROKERS"

# 4. Посмотреть DLQ и лаг consumer-группы
rpk topic consume trip.commands.v1.dlq --num 1 --brokers "$BROKER_BROKERS"
rpk group describe trip-service --brokers "$BROKER_BROKERS"
```

## Архитектура

```text
cmd/trip-service/                 точка входа: конфиг, container.New, сигналы остановки
internal/
  config/                         переменные окружения (HTTP, gRPC, PG, OTel, Push gRPC, Kafka)
  container/                      composition root и последовательный graceful shutdown
  domain/trip/                    доменные сущности Trip и Position, инварианты, ошибки
  model/                          межслойные DTO (включая TripCompletedEvent, CreateTripCommand)
  usecase/trip/
    create/, get/, finish/        базовые сценарии (finish опционально публикует событие и закрывает стримы)
    addposition/, listpositions/  маршрут поездки (addposition опционально рассылает координаты в Hub)
    createfromcommand/            идемпотентное создание поездки по команде с processed_commands
  http/                           chi-роутер, RFC 9457 Problem, REST-ручки и middleware
  grpc/
    server.go                     сборка gRPC-сервера, reflection, health, interceptor-ы
    domainerror/                  единый маппинг доменных ошибок в gRPC codes
    interceptor/                  Recover, Logging и Metrics (rpc.server.duration)
    trip/
      convert/                    proto ↔ model/domain конвертеры
      create/, get/, finish/      unary-хендлеры поездок
      addposition/, listpositions/ unary-хендлеры координат
      watchpositions/             server-streaming хендлер WatchTripPositions
  stream/positions/               in-memory Hub рассылки живых координат подписчикам
  consumer/tripcommands/          обработка CreateTripCommand, валидация, трассировка и маршрутизация в DLQ
  worker/positions/               сканер устаревших поездок, очередь и worker pool
  gateway/push/                   gRPC-клиент PushService/SendPush со сквозным W3C TraceContext
  repository/trip/                PostgreSQL-репозиторий (trips, trip_positions, processed_commands)
  infra/
    postgres/                     pgxpool с otelpgx и транзакционный manager
    kafka/                        Carrier W3C TraceContext, Producer (events + DLQ) и Consumer (per-partition + lag)
    telemetry/                    OpenTelemetry SDK, JSON slog и метрики ЛР2–ЛР4
  generated/                      сгенерированный OpenAPI, protobuf и gRPC код
migrations/                       SQL-миграции goose (00001–00005)
contracts/                        контракты курса (proto, openapi, events, schema)
```

## Observability (логи, метрики, трейсы)

- **Сквозная трассировка (доп. задание):** поддерживается единый W3C `TraceContext` (`traceparent`) через HTTP (`otelhttp`), gRPC metadata (`otelgrpc`), исходящие gRPC-вызовы в `push-service` и заголовки Kafka (`kafka.HeaderCarrier` при публикации событий и чтении команд), а также span links от сканера к воркеру опроса.
- **Метрики:**
  - HTTP и БД: `http.server.request.duration`, `http.server.active_requests`, `db.client.operation.duration`.
  - gRPC: `rpc.server.duration` (`rpc.method`, `rpc.grpc.status_code`), `rpc.client.duration` (`rpc.method`, `rpc.grpc.status_code`).
  - Брокер: `messaging.publish.duration` (`messaging.destination.name`), `tripgo.events.published` (`event_type`, `result=ok|error`), `tripgo.commands.consumed` (`result=ok|duplicate|dlq`), `tripgo.consumer.lag`.
  - Поездки и сканер: `tripgo.trips.created`, `tripgo.trips.completed`, `tripgo.positions.saved`, `tripgo.stale_checks`, `tripgo.position_requests.*`.
