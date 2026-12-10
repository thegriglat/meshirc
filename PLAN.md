# meshirc: план

Самодостаточный p2p-чат в стиле IRC: один бинарник = узел сети + хранилище + TUI.
Без серверов. Каналы с общим секретом, история в Merkle-DAG журнале в IPFS,
файлы в IPFS, зашифрованные ключом канала.

## Решения

| Тема | Решение |
|---|---|
| Язык | Go 1.26 (go-libp2p, go-libp2p-pubsub, kad-dht, ipfs-lite, bubbletea, modernc sqlite) |
| Сеть | Публичная IPFS DHT + mDNS, relay v2, hole punching, AutoNAT |
| Идентичность | Ed25519-ключ узла (PeerID). Ник = отображаемое имя, показывается как `nick·abcd` (последние 4 символа PeerID) |
| Канал | `#имя` + секрет. Без секрета = публичный канал (ключи выводятся из имени) |
| Ключи | HKDF-SHA256 из секрета → topic, msg key, file key, rendezvous (`"rdv"+номер суток UTC`, меняется ежедневно) (`internal/crypto`) |
| Сообщения | Тело (JSON `model.Body`) шифруется XChaCha20-Poly1305 ключом msg, кладётся в запись журнала |
| История | Свой append-only Merkle-DAG журнал (`internal/mlog`), блоки в IPFS, подписи авторов. Редактирования/удаления нет |
| Синхронизация | Новая запись рассылается целиком через gossipsub; пропуски докачиваются по `prev` через bitswap |
| Файлы | Стандартный формат age (filippo.io/age) с получателем `meshirc-psk` на ключе file → UnixFS в IPFS → в канал уходит запись с CID |
| Хранение файлов | Участники авто-скачивают файлы своих каналов ≤ 50 MB (блоки остаются в локальном блоксторе) |
| Личка | Прямой libp2p-стрим `/meshirc/dm/1.0.0` (Noise = E2E), только онлайн |
| Приглашения | `meshirc://join/<chan>?k=<secret>&p=<peerID>`, `/invite nick` шлёт ссылку в личку |
| Локальное хранилище | SQLite: кэш сообщений, каналы с секретами, ники, состояние журналов. Источник истины — DAG |
| Данные | `$XDG_DATA_HOME/meshirc` (по умолчанию `~/.local/share/meshirc`): `identity.key`, `ipfs/`, `meshirc.db` |

## Пакеты

```
cmd/meshirc      main: флаги, сборка всего, запуск TUI или --headless
internal/model   общие типы (Body, Message, FileRef, Channel)
internal/crypto  HKDF, Seal/Open, потоковое шифрование файлов
internal/invite  meshirc:// ссылки
internal/mlog    Merkle-DAG журнал поверх BlockStore + State
internal/node    libp2p + DHT + mDNS + gossipsub + ipfs-lite + DM-протокол
internal/store   SQLite
internal/chat    ядро: каналы, DM, файлы, события для UI (Backend)
internal/tui     bubbletea UI поверх chat.Backend
```

Контракты (сигнатуры и комментарии) уже лежат в `.go`-файлах скелета.
Менять публичные сигнатуры можно только если иначе никак, и с пометкой в отчёте.

## Протокол канала (gossipsub, реализует chat)

Топик = `ChannelKeys.Topic`. Сообщения топика — JSON-конверт:

```json
{"t":"entry","b":"<base64 сырого блока записи>"}
{"t":"heads","h":["<cid>", "..."]}
```

- Отправка: `body := Seal(MsgKey, json(model.Body), ad=[]byte(topic))` →
  `log.Append(body)` → publish `entry`.
- Приём `entry`: `log.Ingest(raw)` → для каждой новой записи `Open` → `model.Message` →
  `store.AddMessage` → `EvMessage`. Не расшифровалось — пропустить молча.
- `heads` рассылается: при входе в канал, когда в топик пришёл новый пир (`PeerJoins`),
  и раз в 60 с. Приём `heads`: `log.Sync(heads, maxDepth)` в фоне
  (maxDepth = 500 при первом входе в канал, дальше 0).
- `Rendezvous(Topic, ChannelKeys.Rendezvous)` пока канал открыт (точки встречи текущих и прошлых суток, ротация без перезапуска); при входе по ссылке
  дополнительно `Connect(inviter)`.

## DM (реализует chat)

Payload по `/meshirc/dm/1.0.0` = JSON `model.Body` (kind text/action/invite).
Сохраняется в store с `Buffer = "@<peerID>"`, ID = случайный.

## Раздача ключа канала через age (фаза 2)

Секрет канала не передаётся в открытом виде: он шифруется age на X25519-ключи
получателей.

- У каждого узла есть age-идентичность `DataDir/age.key` (`age.GenerateX25519Identity`),
  отдельная от libp2p-ключа.
- Публичный ключ `age1…` кладётся в каждое тело сообщения (`model.Body.Age`) и в DM.
  Запись журнала подписана ключом узла, значит связка PeerID ↔ age-ключ заверена.
  store хранит age-ключ рядом с ником пира.
- `/id` показывает свою визитку `meshirc://id/<peerID>?age=<age1…>`: ей можно
  обменяться где угодно, чтобы позвать человека, с которым ещё нет общих каналов.
- **Адресное приглашение**: `meshirc://join/<chan>?e=<base64url(age-шифротекст секрета)>&p=<inviter>`.
  Открыть его может только адресат, поэтому такую ссылку можно слать через
  любой небезопасный мессенджер. `/invite nick` делает такую ссылку и шлёт в личку;
  `/invite age1…` или `/invite meshirc://id/…` просто печатает ссылку.
  Ссылка с `k=` (секрет открытым текстом) остаётся для публичных и «кому угодно» приглашений.
- **`/rekey` (потом)**: новый секрет шифруется age на ключи оставшихся участников
  и публикуется записью в *старом* журнале канала. Исключённый участник её не откроет —
  так решается удаление из канала.

## Команды TUI

```
/join #chan [secret] | /join meshirc://...   /create #chan     /part [#chan]
/nick name   /msg nick text   /me text   /invite nick [#chan]  /link [#chan]
/share path  /get <cid|префикс> [dir]    /who   /peers   /id   /help   /quit
```

Клавиши: Ctrl+N/Ctrl+P или Alt+1..9 — буферы, PgUp/PgDn — прокрутка
(PgUp в начале подгружает старую историю через `History(before)`), Tab — дополнение ника.

## Фазы

### Фаза 0 — скелет (сделано)
Структура, контракты, go.mod, CI.

### Фаза 1 — параллельно, каждый агент в своём worktree
| Агент | Пакеты | Проверка |
|---|---|---|
| A | `crypto`, `invite` | unit-тесты: векторы, roundtrip, файлы через age: чужой ключ, порча, обрезка; разбор ссылок |
| B | `mlog` (+ `MemState`, `MemBlockStore` для тестов) | unit-тесты: append/ingest, ветвление и слияние голов, подделка подписи, чужой log id, maxDepth, повторный Sync |
| C | `node` | тест: два узла в одном процессе (NoDHT, без mDNS, прямой Connect по адресу): gossipsub, блоки через bitswap, файл через AddFile/GetFile, DM |
| D | `store` | unit-тесты всех методов, повторное открытие БД |
| E | `tui` (+ фейковый Backend) | unit-тесты разбора команд и модели (teatest/Update), сборка демо `go run ./internal/tui/demo` |

### Фаза 1 — итог
Сделано. ipfs-lite не собирается с kad-dht v0.43, поэтому `node` собран прямо на boxo
(bitswap, blockservice, UnixFS). В DHT ничего не анонсируется и не ищется (ни блоки журнала, ни файлы): bitswap спрашивает подключённых пиров.

### Фаза 2 — параллельно
| Агент | Что | Проверка |
|---|---|---|
| F | `chat.Client`, `cmd/meshirc` (+ `--headless`), интеграционный тест | два клиента в процессе: сообщения, догон истории, файл, DM, invite (k= и e=) |
| G | `keys` (age-идентичность, SealSecret, ID card), `invite` (параметр `e`), `store` (SetPeerAge/PeerAge, миграция 2), фикс порядка записи в `mlog`, `/id` в TUI | unit-тесты |

F пишет код против контрактов G (заглушки уже лежат); сводим после обоих.

### Фаза 3 — проверка (я)
Ревью диффов, `go vet`, `go test -race ./...`, ручной прогон двух экземпляров
`--headless` и TUI, релизная сборка под linux/mac/windows.

## Статус (2026-12-10)

Фазы 0–2 сделаны, ручная проверка пройдена: три узла через `--connect` — канал, `/me`,
файл (байт в байт), личка, адресное приглашение по визитке и по нику, чужой не открывает.
TUI запускается. Через публичную DHT узлы находят друг друга за 20–40 с.

Известное ограничение (решено пока не трогать): за NAT без успешного hole punching
соединение идёт только через публичный relay (Limited), и gossipsub по нему не работает.

## Потом
Снимки журнала для быстрой первой загрузки, `/rekey`, офлайн-личка,
модерация (опы как подписанный список ключей), своя закрытая сеть (PSK).
