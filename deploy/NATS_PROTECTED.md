# Защищённый профиль JetStream (N1)

Профиль опционален и рассчитан на один брокер NATS 2.11.8. Он требует TLS
handshake-first с проверкой имени и отдельным CA; аутентификация — NKey по
challenge, а не пароль в URL. В каждом клиенте задайте
`PODTEST_NATS_PROFILE=protected`, `PODTEST_NATS_CA=/absolute/ca.crt` и адрес
`tls://host:port`. Backend читает адрес из `NATS_URL`, Invoker — из
`PODTEST_NATS_URL`. Сертификат должен покрывать DNS-имена или IP, по которым
подключаются клиенты, включая `nats` внутри Compose. Не отключайте проверку TLS.

| Роль | Путь к seed | Права |
| --- | --- | --- |
| Одноразовый `backend queue-bootstrap` | `PODTEST_NATS_BOOTSTRAP_SEED` | Информация и создание одного stream и двух consumers; обновление списка subjects при переходе с Standard-only |
| Backend `worker` | `PODTEST_NATS_PUBLISHER_SEED` | Два job subjects и inbox для PubAck, без операций управления |
| `serve-standard` | `PODTEST_NATS_CONSUMER_SEED` | INFO, pull и ACK/NAK/TERM только своего durable, свой inbox |
| `serve-lua` | `PODTEST_NATS_CONSUMER_SEED` | То же только для Lua, отдельный inbox и отдельный seed |

Замените `key_bootstrap`, `key_publisher`, `key_standard`, `key_lua` в `broker/users.conf`
на публичные User NKeys, по одному назначению на ключ; приватные seeds храните
отдельно с правами `0600`. Для нескольких экземпляров добавляйте отдельные
публичные ключи с соответствующим набором permissions. Не копируйте seed в
конфиг брокера, образ, окружение песочницы или общий каталог. Bootstrap-ключ
не монтируется в runtime worker. Runbook использует `-f compose.nats-protected.yaml`
после основных Compose-файлов и `PODTEST_NATS_SITE_DIR` с каталогами:

- `broker/`: копия `deploy/nats-protected.conf` под именем `nats.conf`, `users.conf`,
  `server.crt`, `server.key`; доступ только у оператора и UID брокера;
- `publisher/`: `ca.crt`, `publisher.seed`; доступ только у UID worker.

Сохраните тот же Compose project и volume `/data`. При добавлении профиля к
systemd-установке включите overlay в `PODTEST_COMPOSE_EXTRA_ARGS` и передайте
абсолютный `PODTEST_NATS_SITE_DIR` через локальное окружение сервиса; Ansible
профиль сам не включает. Loopback или защищённый туннель оставьте дополнительным
сетевым барьером. Не добавляйте публичный или plaintext fallback.

## Переключение и откат

1. На изолированном стенде проверьте принятую пару и CA. На площадке закройте
   приём, остановите publisher и Invokers, сохраните backup JetStream и
   конфигурации, запишите состояние stream и обоих durable (pending, ack pending,
   delivered). Подготовьте конфиги и права до перезапуска.
2. Пересоздайте **только** контейнер брокера с overlay и тем же volume (`up -d
   --no-deps --force-recreate nats` с прежним project). Не используйте `down -v`.
   С доверенного хоста или через ограниченный туннель выполните одноразовый
   `backend queue-bootstrap` с bootstrap-ключом и новым TLS-адресом; SQL для этой
   команды не нужен. Сравните состояние durable до и после. При несовместимой
   конфигурации остановитесь, не удаляйте stream или durable.
3. Запустите publisher с overlay и воркеры с новыми CA и seed. Проверьте
   backlog, реальные задания Standard и Lua и подтверждения; затем откройте приём.
4. При откате снова закройте приём и остановите участников очереди. Возвращайте
   предыдущий комплект только в прежнюю изолированную топологию или за
   ограниченным защищённым туннелем, с тем же volume и durable. Не подменяйте
   текущие данные старым backup при обычном откате конфигурации.

Ротация: добавьте новый публичный ключ той же роли, проверьте конфиг и
перечитайте его (`SIGHUP`). Перезапустите только выбранный экземпляр с новым
seed, проверьте работу, удалите старый публичный ключ и снова перечитайте конфиг.
У отозванного клиента соединение должно закрыться, а другие роли продолжить
работу. Для обновляемых файлов монтируйте каталог, как в overlay: атомарная
замена файла не обновляет отдельный bind mount на старый inode.
