# go-musthave-metrics-tpl

Шаблон репозитория для трека «Сервер сбора метрик и алертинга».

## Начало работы

1. Склонируйте репозиторий в любую подходящую директорию на вашем компьютере.
2. В корне репозитория выполните команду `go mod init <name>` (где `<name>` — адрес вашего репозитория на GitHub без префикса `https://`) для создания модуля.

## Обновление шаблона

Чтобы иметь возможность получать обновления автотестов и других частей шаблона, выполните команду:

```
git remote add -m v2 template https://github.com/Yandex-Practicum/go-musthave-metrics-tpl.git
```

Для обновления кода автотестов выполните команду:

```
git fetch template && git checkout template/v2 .github
```

Затем добавьте полученные изменения в свой репозиторий.

## Запуск автотестов

Для успешного запуска автотестов называйте ветки `iter<number>`, где `<number>` — порядковый номер инкремента. Например, в ветке с названием `iter4` запустятся автотесты для инкрементов с первого по четвёртый.

При мёрже ветки с инкрементом в основную ветку `main` будут запускаться все автотесты.

Подробнее про локальный и автоматический запуск читайте в [README автотестов](https://github.com/Yandex-Practicum/go-autotests).

## Структура проекта

Приведённая в этом репозитории структура проекта является рекомендуемой, но не обязательной.

Это лишь пример организации кода, который поможет вам в реализации сервиса.

При необходимости можно вносить изменения в структуру проекта, использовать любые библиотеки и предпочитаемые структурные паттерны организации кода приложения, например:
- **DDD** (Domain-Driven Design)
- **Clean Architecture**
- **Hexagonal Architecture**
- **Layered Architecture**

## Сборка

При старте сервер и агент печатают версию, дату и коммит сборки. Значения задаются флагами линковщика, без них выводится `N/A`. Команды для bash (Linux, macOS, Git Bash):

```
go build -ldflags "-X main.buildVersion=v1.0.0 -X 'main.buildDate=$(date +'%Y-%m-%d %H:%M:%S')' -X main.buildCommit=$(git rev-parse --short HEAD)" -o cmd/server/server ./cmd/server
go build -ldflags "-X main.buildVersion=v1.0.0 -X 'main.buildDate=$(date +'%Y-%m-%d %H:%M:%S')' -X main.buildCommit=$(git rev-parse --short HEAD)" -o cmd/agent/agent ./cmd/agent
```

## Запуск

```
go run ./cmd/server -a localhost:8080 --audit-file /tmp/audit.log
go run ./cmd/agent -a localhost:8080 -p 2 -r 10
```

Настройки задаются файлом конфигурации, флагами и переменными окружения. Флаг важнее файла, переменная окружения важнее флага. С `-d` метрики хранятся в PostgreSQL, если база доступна, иначе в памяти с сохранением в файл.

Сервер:

| Флаг | Переменная | Ключ в файле | По умолчанию | Что задаёт |
|---|---|---|---|---|
| `-a` | `ADDRESS` | `address` | `localhost:8080` | адрес и порт сервера |
| `-i` | `STORE_INTERVAL` | `store_interval` | `300` | период сохранения в файл в секундах, `0` значит писать сразу |
| `-f` | `STORE_FILE`, `FILE_STORAGE_PATH` | `store_file` | `/tmp/metrics-db.json` | файл для хранения метрик, `STORE_FILE` важнее прежнего имени `FILE_STORAGE_PATH` |
| `-r` | `RESTORE` | `restore` | `true` | загружать метрики из файла при старте |
| `-d` | `DATABASE_DSN` | `database_dsn` | не задано | строка подключения к PostgreSQL |
| `-k` | `KEY` | `key` | не задано | ключ подписи запросов и ответов |
| `--audit-file` | `AUDIT_FILE` | `audit_file` | не задано | файл для событий аудита, без него аудит в файл выключен |
| `--audit-url` | `AUDIT_URL` | `audit_url` | не задано | адрес приёмника событий аудита, без него отправка выключена |
| `-crypto-key` | `CRYPTO_KEY` | `crypto_key` | не задано | файл с приватным ключом RSA, без него запросы не расшифровываются |
| `-t` | `TRUSTED_SUBNET` | `trusted_subnet` | не задано | доверенная подсеть агентов в нотации CIDR, без неё метрики принимаются от всех |
| `-grpc-address` | `GRPC_ADDRESS` | `grpc_address` | не задано | адрес и порт gRPC-сервера, без него gRPC выключен |
| `-c`, `-config` | `CONFIG` | | не задано | файл конфигурации в формате JSON |

Агент:

| Флаг | Переменная | Ключ в файле | По умолчанию | Что задаёт |
|---|---|---|---|---|
| `-a` | `ADDRESS` | `address` | `localhost:8080` | адрес сервера |
| `-p` | `POLL_INTERVAL` | `poll_interval` | `2` | период опроса метрик в секундах |
| `-r` | `REPORT_INTERVAL` | `report_interval` | `10` | период отправки в секундах |
| `-k` | `KEY` | `key` | не задано | ключ подписи отправляемых данных |
| `-l` | `RATE_LIMIT` | `rate_limit` | `1` | число одновременных запросов к серверу |
| `-crypto-key` | `CRYPTO_KEY` | `crypto_key` | не задано | файл с публичным ключом RSA сервера, без него метрики уходят открытыми |
| `-protocol` | `PROTOCOL` | `protocol` | `http` | протокол отправки метрик, `http` или `grpc` |
| `-grpc-address` | `GRPC_ADDRESS` | `grpc_address` | не задано | адрес gRPC-сервера, обязателен при `-protocol grpc` |
| `-c`, `-config` | `CONFIG` | | не задано | файл конфигурации в формате JSON |

## Файл конфигурации

Файл задаёт базовые настройки, а флаги и переменные окружения перекрывают отдельные параметры. Ключ, которого нет в файле, оставляет значение по умолчанию. Периоды в файле записываются строкой в формате Go (`"1s"`, `"500ms"`, `"5m"`), во флагах и переменных окружения это целое число секунд от 0 до 9223372036, больше `time.Duration` не вмещает. Отрицательный период или число вне этого диапазона сервер и агент отклоняют при старте. Комментарии в файле не допускаются, их нет в стандартном JSON.

Сервер:

```json
{
  "address": "localhost:8080",
  "restore": true,
  "store_interval": "1s",
  "store_file": "/tmp/metrics-db.json",
  "database_dsn": "",
  "crypto_key": "keys/private.pem",
  "trusted_subnet": "192.168.1.0/24",
  "grpc_address": "localhost:3200"
}
```

Агент:

```json
{
  "address": "localhost:8080",
  "report_interval": "10s",
  "poll_interval": "2s",
  "protocol": "http",
  "crypto_key": "keys/public.pem"
}
```

```
go run ./cmd/server -c server.json -a localhost:9090
CONFIG=agent.json go run ./cmd/agent
```

## Шифрование

Агент с публичным ключом сервера шифрует тело каждого запроса, сервер с приватным ключом его расшифровывает. Для каждого запроса агент берёт новый ключ AES-256 и шифрует им сжатое тело в режиме GCM, а сам ключ шифрует RSA-OAEP с SHA-256 и передаёт в заголовке `X-Encrypted-Key`. Целиком тело через RSA не пропустить: ключ на 2048 бит шифрует не больше 190 байт за раз.

Пару ключей создаёт утилита `cmd/keygen`, существующие файлы она не перезаписывает:

```
go run ./cmd/keygen -out keys
go run ./cmd/server -crypto-key keys/private.pem
go run ./cmd/agent -crypto-key keys/public.pem
```

Подойдут и ключи из openssl. Приватный ключ читается в PKCS #1 и PKCS #8, публичный в PKIX, PKCS #1 или из сертификата X.509:

```
openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out private.pem
openssl pkey -in private.pem -pubout -out public.pem
```

Запросы без заголовка `X-Encrypted-Key` сервер пропускает как есть, так же как запросы без подписи. Запрос, который не удалось расшифровать, получает `400 Bad Request`.

## Размер запроса

Сервер принимает тело запроса не больше 1 МиБ, такой же предел действует для JSON после распаковки gzip. Батч агента занимает единицы килобайт. Запрос с телом больше предела получает `413 Request Entity Too Large`. Если длина известна из `Content-Length`, сервер отклоняет запрос, не читая тело, иначе обрывает чтение на пределе. Так буферы для расшифровки и проверки подписи не вырастают больше 1 МиБ.

## Доверенная подсеть

Агент передаёт IP-адрес своего хоста в заголовке `X-Real-IP`. Адрес определяется при старте: это адрес интерфейса, через который хост отправляет пакеты на сервер. Если имя сервера разрешается и в IPv4, и в IPv6, как `localhost`, агент берёт IPv4: сервер, запущенный на таком имени, слушает IPv4.

С `-t` сервер принимает метрики на `/update/` и `/updates/` только от агентов, чей адрес входит в подсеть. Запрос без заголовка, с адресом вне подсети или с неразборчивым адресом получает `403 Forbidden`. Подсеть проверяется до чтения тела, расшифровки и проверки подписи, поэтому запрос извне получает `403`, даже если подпись неверна или тело больше предела. Чтение метрик, страница со списком и `/ping` доступны всем. Без `-t` ограничений нет.

```
go run ./cmd/server -t 192.168.1.0/24
TRUSTED_SUBNET=10.0.0.0/8 go run ./cmd/server
```

Заголовку можно верить, только если его выставляет агент или прокси перед сервером, а не произвольный клиент. Если сервер открыт в интернет без прокси, клиент подставит в `X-Real-IP` любой адрес.

## gRPC

Сервер принимает метрики и по gRPC, если задан `-grpc-address`. HTTP при этом работает как раньше. Агент выбирает протокол флагом `-protocol`, по умолчанию `http`:

```
go run ./cmd/server -grpc-address localhost:3200
go run ./cmd/agent -protocol grpc -grpc-address localhost:3200
```

Протокол описан в `internal/proto/metrics.proto`. Метод `UpdateMetrics` принимает батч и сохраняет его целиком: если у одной из метрик нет имени, тип неизвестен или gauge равен NaN или бесконечности, сервер отвечает кодом `InvalidArgument` и не сохраняет ничего. Проверка общая с HTTP, там на такую метрику сервер отвечает `400`, а на метрику без имени `404`.

IP-адрес своего хоста агент передаёт в метаданных `x-real-ip`. С `-t` перехватчик на сервере пропускает только вызовы с адресом из доверенной подсети, остальные получают код `PermissionDenied`.

Сообщение больше 1 МиБ сервер отклоняет кодом `ResourceExhausted`: предел тот же, что у тела HTTP-запроса. Размер проверяется раньше перехватчиков, поэтому слишком большое сообщение получает `ResourceExhausted` и от агента вне подсети.

По gRPC метрики уходят без TLS, подписи и шифрования, `-k` и `-crypto-key` агента действуют только для HTTP. Если они заданы вместе с `-protocol grpc`, агент предупреждает об этом в логе, а файл ключа не читает.

Код в `internal/proto` сгенерирован из `metrics.proto` с Opaque API: поля сообщений закрыты, значения читаются геттерами, а сообщения собираются билдерами. Генерировали protoc 36.2, protoc-gen-go v1.36.12 и protoc-gen-go-grpc v1.6.2. Чтобы перегенерировать код, нужны `protoc`, `protoc-gen-go` и `protoc-gen-go-grpc` в `PATH`:

```
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2
go generate ./internal/proto
```

## Остановка

Сервер и агент штатно завершаются по `SIGINT` (Ctrl+C), `SIGTERM` и `SIGQUIT`.

- Сервер перестаёт принимать соединения и до 5 сек ждёт начатые запросы, в том числе вызовы gRPC. Потом сохраняет метрики в файл, дописывает события аудита и закрывает соединения с базой.
- Агент перестаёт опрашивать метрики и до 5 сек досылает батчи из очереди. Последний снимок, в том числе накопленный `PollCount`, он отправляет только после ответов на все прежние батчи, иначе старый батч, который сервер обработал позже, перезаписал бы свежие gauge. `PollCount` из батчей, которые сервер отклонил, попадает в этот снимок. Что не ушло за 5 сек, теряется, в логе об этом предупреждение.

Второй сигнал во время остановки завершает процесс сразу. В Windows `SIGQUIT` не приходит, остановка работает по Ctrl+C и при закрытии консоли.

## Статический анализ

Линтер `cmd/linter` запускает анализатор `exitcheck`. Он сообщает о любом вызове `panic`, а также о вызовах `os.Exit` и `Fatal`, `Fatalf`, `Fatalln` из пакета `log` вне функции `main` пакета `main`. Методы `*log.Logger` с теми же именами тоже считаются. Сгенерированные файлы, например моки mockery, не проверяются.

```
go run ./cmd/linter ./...
```

Его также можно подключить к `go vet`, в CI (workflow `linter.yml`) он работает через `-vettool`:

```
go install ./cmd/linter
go vet -vettool="$(go env GOPATH)/bin/linter" ./...
```

## Генерация методов Reset

Генератор `cmd/reset` проходит по пакетам начиная с указанного каталога, по умолчанию текущего. Для каждой структуры с комментарием `// generate:reset` он пишет метод `Reset()` в файл `reset.gen.go` того же пакета.

```
go run ./cmd/reset
```

`go generate ./...` перегенерирует только пакеты с директивой `//go:generate go run github.com/mgfan1/go-metrics/cmd/reset .`, сейчас это `internal/middleware`.

| Поле | Как сбрасывается |
|---|---|
| число, строка, bool | нулевое значение |
| слайс | `s = s[:0]`, ёмкость остаётся |
| мапа | `clear(m)` |
| тип со своим методом `Reset()` | вызов `Reset()`, помеченные структуры считаются такими ещё до генерации |
| указатель на число, строку, слайс, мапу, указатель или тип с `Reset()` | если не `nil`, значение сбрасывается по тем же правилам |
| указатель на другое, например на структуру без `Reset()` | `nil`, общий объект вроде `*log.Logger` не затирается |
| структура без `Reset()`, массив | `T{}` |
| интерфейс, канал, функция | `nil` |

Эталоны тестов генератора обновляются командой `go test ./cmd/reset -update`.

## Пул объектов

`internal/pool` даёт типизированный пул поверх `sync.Pool` для типов с методом `Reset()`: `pool.New(newFn)`, `Get()` и `Put(x)`. `Put` сбрасывает объект перед возвратом в пул, поэтому `Get` отдаёт чистый объект. Через пул переиспользуются обёртка ответа `hashWriter` с её буфером, буферы проверки подписи и распаковщики gzip в middleware. Метод `Reset()` для `hashWriter` сгенерирован `cmd/reset`. Компрессоры `gzip.Writer` в `internal/compress` остались на `sync.Pool`: их `Reset` принимает `io.Writer` и под ограничение `Resetter` не подходит.

## Профилирование памяти

Профиль снимается бенчмарками полного HTTP-пути сервера из `internal/handler/bench_test.go`. В них работает роутер со всеми middleware и хранилищем в памяти. Запросы те же, что приходят на сервер: батч агента из 35 метрик со сжатием gzip и подписью, обновление одной метрики в JSON, чтение значения и страница со списком метрик. Число итераций фиксировано, поэтому профили до и после правок можно сравнивать напрямую.

```
go test ./internal/handler -run '^$' -bench . -benchtime 2000x -memprofilerate 1 -memprofile profiles/base.pprof
```

В `profiles/base.pprof` 92% всей выделенной памяти приходилось на `compress/flate.NewWriter`. Это видно в `go tool pprof -top`, а `-peek` и `-list` показали источник: middleware gzip создавал новый компрессор на каждый ответ, около 800 КБ за раз. Ещё 2,6% давал `gzip.NewReader` на каждый сжатый запрос.

Что исправлено:

- Компрессоры gzip берутся из общего пула в `internal/compress` и сбрасываются через `Reset`, им пользуются middleware сервера и агент при отправке батча. Распаковщики запросов переиспользуются в middleware так же.
- Буферы для подписи в `HashSign` и `HashCheck` тоже берутся из пула. Буфер больше 64 КБ обратно в пул не кладётся, чтобы один большой запрос не держал память.

После правок тот же прогон сохранён в `profiles/result.pprof`. Сравнение:

```
go tool pprof -top -diff_base=profiles/base.pprof profiles/result.pprof
```

```
Type: alloc_space
Time: 2026-11-12 03:08:21 +07
Showing nodes accounting for -3202858.86kB, 93.83% of 3413564.19kB total
Dropped 165 nodes (cum <= 17067.82kB)
      flat  flat%   sum%        cum   cum%
-2558953.97kB 74.96% 74.96% -3111321.22kB 91.15%  compress/flate.NewWriter (inline)
-537064.88kB 15.73% 90.70% -537064.88kB 15.73%  compress/flate.(*compressor).initDeflate (inline)
-63744.11kB  1.87% 92.56% -63744.11kB  1.87%  compress/flate.(*dictDecoder).init (inline)
-26656.30kB  0.78% 93.35% -26656.30kB  0.78%  compress/flate.(*huffmanEncoder).generate
-15002.25kB  0.44% 93.79% -78746.41kB  2.31%  compress/flate.NewReader
   -1375kB  0.04% 93.83% -88625.25kB  2.60%  compress/gzip.NewReader (inline)
  -62.50kB 0.0018% 93.83% -1564375.99kB 45.83%  github.com/mgfan1/go-metrics/internal/handler.(*MetricsHandler).Router.HashSign.func5.1
    0.09kB 2.7e-06% 93.83% -78746.27kB  2.31%  compress/gzip.(*Reader).readHeader
    0.05kB 1.4e-06% 93.83% -1669154.78kB 48.90%  github.com/mgfan1/go-metrics/internal/handler.BenchmarkUpdatesFromAgent
         0     0% 93.83% -26656.30kB  0.78%  compress/flate.(*Writer).Close (inline)
         0     0% 93.83% -26656.30kB  0.78%  compress/flate.(*compressor).close
         0     0% 93.83% -26656.30kB  0.78%  compress/flate.(*compressor).deflate
         0     0% 93.83% -552367.25kB 16.18%  compress/flate.(*compressor).init
         0     0% 93.83% -26656.30kB  0.78%  compress/flate.(*compressor).writeBlock
         0     0% 93.83% -17770.94kB  0.52%  compress/flate.(*huffmanBitWriter).indexTokens
         0     0% 93.83% -26656.30kB  0.78%  compress/flate.(*huffmanBitWriter).writeBlock
         0     0% 93.83% -86933.77kB  2.55%  compress/gzip.(*Reader).Reset
         0     0% 93.83% -26656.30kB  0.78%  compress/gzip.(*Writer).Close
         0     0% 93.83% -3111321.22kB 91.15%  compress/gzip.(*Writer).Write
         0     0% 93.83% -3248553.20kB 95.17%  github.com/go-chi/chi/v5.(*Mux).ServeHTTP
         0     0% 93.83% -1573765.10kB 46.10%  github.com/go-chi/chi/v5.(*Mux).routeHTTP
         0     0% 93.83% -1566064.20kB 45.88%  github.com/mgfan1/go-metrics/internal/handler.(*MetricsHandler).List
         0     0% 93.83% -16740.69kB  0.49%  github.com/mgfan1/go-metrics/internal/handler.(*MetricsHandler).Router.HashCheck.func6.1
         0     0% 93.83% -3245197.38kB 95.07%  github.com/mgfan1/go-metrics/internal/handler.(*MetricsHandler).Router.Logging.func4.1
         0     0% 93.83% -1582822.27kB 46.37%  github.com/mgfan1/go-metrics/internal/handler.BenchmarkListPage
         0     0% 93.83% -3248553.20kB 95.17%  github.com/mgfan1/go-metrics/internal/handler.serveOK
         0     0% 93.83% -26574.32kB  0.78%  github.com/mgfan1/go-metrics/internal/middleware.(*gzipWriter).Close (partial-inline)
         0     0% 93.83% -3111610.19kB 91.15%  github.com/mgfan1/go-metrics/internal/middleware.(*gzipWriter).Write
         0     0% 93.83% -1547637.45kB 45.34%  github.com/mgfan1/go-metrics/internal/middleware.(*hashWriter).flush
         0     0% 93.83% -3245197.38kB 95.07%  github.com/mgfan1/go-metrics/internal/middleware.Gzip.func1
         0     0% 93.83% -34000.55kB     1%  github.com/mgfan1/go-metrics/internal/middleware.Gzip.func1.2
         0     0% 93.83% -1566065.05kB 45.88%  html/template.(*Template).Execute
         0     0% 93.83% -3245197.38kB 95.07%  net/http.HandlerFunc.ServeHTTP
         0     0% 93.83% -3251975.59kB 95.27%  testing.(*B).run1.func1
         0     0% 93.83% -3251975.46kB 95.27%  testing.(*B).runN
         0     0% 93.83% -1566065.05kB 45.88%  text/template.(*Template).Execute (inline)
         0     0% 93.83% -1566065.05kB 45.88%  text/template.(*Template).execute
         0     0% 93.83% -1566065.05kB 45.88%  text/template.(*state).walk
```

Бенчмарки до и после, `go test ./internal/... -run '^$' -bench . -benchmem`. Время на операцию сильно зависит от загрузки машины, поэтому в таблице только память:

| Бенчмарк | B/op до | B/op после | allocs/op до | allocs/op после |
|---|---|---|---|---|
| `handler` UpdatesFromAgent | 891 851 | 29 384 | 217 | 183 |
| `handler` ListPage | 838 899 | 25 573 | 518 | 498 |
| `middleware` Gzip | 869 332 | 7 907 | 53 | 27 |
| `middleware` Hash | 16 680 | 9 954 | 53 | 46 |
| `agent` Send | 867 795 | 27 220 | 144 | 105 |

Остаток в `profiles/result.pprof` примерно поровну делят тестовая обвязка `httptest` и компрессоры, которые пул создаёт заново после очистки сборщиком мусора.
