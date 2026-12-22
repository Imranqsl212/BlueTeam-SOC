# Blue SOC

[English README](README.md) · [Демо в браузере](https://imranqsl212.github.io/BlueTeam-SOC/) · [Скачать Lite](https://github.com/Imranqsl212/BlueTeam-SOC/releases/tag/v0.2.0-rc.2) · [Первые задачи](docs/contribute/README.md) · [Apache-2.0](LICENSE)

**Превратите срабатывание в тест правила.** Три запуска одной программы, но только один из них начался из просмотрщика таблиц. Проверьте родительский процесс и сохраните тест, который поймает ошибку при следующей правке.

[![Blue SOC оставляет e06 из трёх совпадений, сохраняет тест и выявляет ошибку в правиле.](docs/screenshots/walkthrough.gif)](https://imranqsl212.github.io/BlueTeam-SOC/)

[Попробовать без установки](https://imranqsl212.github.io/BlueTeam-SOC/) · [Снимок экрана](docs/screenshots/comparison.png) · [Видео MP4](docs/screenshots/case.mp4)

В демо восемь синтетических событий. Перезагрузка страницы сбрасывает изменения. Регистрация и установка не нужны.

Выберите **Русский → Сравнить правила → Сохранить тест → Запустить тест**. Нажмите **Внести ошибку → Проверить черновик**. Вы увидите «Пропуск · e06». Нажмите **Вернуть правило → Запустить тест**, и тест снова пройдёт.

## Установить и запустить одной командой

**Предварительная сборка Lite · RC2** работает без интернета, компилятора, прав администратора и ключа ИИ. Консоль открывается локально в режиме **No AI**. Сборщик не запускается. Для проверки используйте доверенный компьютер и учебные данные. Перед обновлением [проверьте файлы и сделайте резервную копию](docs/lite-preview.md).

### Windows x64

Откройте **64-разрядный Windows PowerShell 5.1 или PowerShell 7** от обычного пользователя. Сначала прочитайте [команду](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/one-command.txt) или [установщик](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/install-windows.ps1). Команда скачивает ZIP, сверяет SHA-256, распаковывает файлы в `%LOCALAPPDATA%\BlueSOC-Lite` и открывает новое окно. Политика выполнения скриптов остаётся прежней.

<details>
<summary>Скопировать команду PowerShell</summary>

```powershell
& { $ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'; $Expected = '6a6d949c57d00cdb84ef9982fabb1a4bfa1551f4c233eac331d14f62e5b1edf0'; $Url = 'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-lite-windows-amd64.zip'; if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64' -or ![Environment]::Is64BitProcess) { throw 'Open 64-bit PowerShell on Windows x64.' }; $Base = $env:LOCALAPPDATA; if ($Base -notmatch '^[A-Za-z]:\\' -or [IO.DriveInfo]::new([IO.Path]::GetPathRoot($Base)).DriveType -ne 'Fixed') { throw 'Use local app storage on a fixed drive.' }; $Dir = [IO.DirectoryInfo]::new($Base); while ($Dir) { if (!$Dir.Exists -or ($Dir.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Use a local folder without links.' }; $Dir = $Dir.Parent }; $Dest = Join-Path $Base 'BlueSOC-Lite'; if (Test-Path -LiteralPath $Dest) { throw 'BlueSOC-Lite already exists. Kept the app and data unchanged.' }; $Stage = New-Item -ItemType Directory -Path (Join-Path $Base ([guid]::NewGuid().ToString('N'))); try { $Zip = Join-Path $Stage.FullName 'lite.zip'; Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $Zip -TimeoutSec 180; if ((Get-FileHash -LiteralPath $Zip -Algorithm SHA256).Hash -ne $Expected) { throw 'Archive SHA-256 mismatch. Nothing was installed.' }; $Tree = Join-Path $Stage.FullName 'install'; Expand-Archive -LiteralPath $Zip -DestinationPath $Tree; [IO.Directory]::Move($Tree, $Dest) } finally { [IO.Directory]::Delete($Stage.FullName, $true) }; Write-Host 'Installed Blue SOC Lite in LocalAppData\BlueSOC-Lite. Ctrl+C stops Lite.'; Start-Process -FilePath "$Dest\app\bluesoc.exe" -WorkingDirectory $Dest -ArgumentList 'start -home data -port 0' }
```

</details>

Откройте напечатанный адрес `127.0.0.1`. Для остановки нажмите **Ctrl+C** в новом окне. Для повторного запуска выполните `& "$env:LOCALAPPDATA\BlueSOC-Lite\app\bluesoc.exe" start -home "$env:LOCALAPPDATA\BlueSOC-Lite\data" -port 0`. [Автономная установка, восстановление и удаление](ops/windows/RUN.md).

### macOS и Linux

Подходят Mac с Apple Silicon или Intel и Linux на ARM64 или x64 с glibc 2.28 или новее. [Проверьте скрипт](ops/install/lite.sh) перед запуском. Он сверит контрольную сумму и установит программу в новую папку `~/.blue-soc`.

```sh
curl -fsSL https://raw.githubusercontent.com/Imranqsl212/BlueTeam-SOC/30551e583b7d5133bfc771ae8ce5340e99d1c118/ops/install/lite.sh | sh -s -- --start
```

Откройте напечатанный адрес `127.0.0.1`. Для остановки нажмите **Ctrl+C**, для повторного запуска выполните `~/.blue-soc/start`. Оба установщика отказываются перезаписывать существующие данные. Список контрольных сумм подписан. У приложений нет издательской подписи и нотариального заверения Apple.

## Запуск демо

**Из исходников** · [Галерея](docs/gallery.md)

Откройте отдельную папку с доступом только для вас на macOS или Linux. Понадобятся Git, Make, Go от 1.24 с включённым CGO, компилятор C, Node.js от 22.18, npm и браузер. [Проверенные платформы](docs/PLATFORMS.md) · [Установка из кэша](docs/quickstart/README.md)

```sh
git clone https://github.com/Imranqsl212/BlueTeam-SOC.git
cd BlueTeam-SOC
make bootstrap
make doctor
make demo PORT=0
```

Если вы уже распаковали архив исходников, начните с `make bootstrap` в его корне. Эта команда загружает зависимости. Затем `make demo PORT=0` работает без интернета, облачной учётной записи, ключа API и модели. Сборщик не запускается.

Откройте адрес с `127.0.0.1`, который терминал напечатает после **Blue SOC Lite**. Если появится приветствие, выберите **Русский → Открыть пример**. На основной панели язык переключает кнопка **RU**. В разделе **Дела** откроется одно дело с восемью синтетическими событиями.

Оставьте терминал открытым. В конце работы выполните `make stop` во втором терминале из той же папки. Данные сохранятся в `.data/lite.db`.

## Намеренно сломайте правило

Следующие шаги выполняются в локальной консоли Lite.

1. В разделе **Дела** выберите `e06` и нажмите **Исходная запись**. Найдите `LedgerExport.exe` и родительский процесс `SheetViewer.exe`.
2. Нажмите **Сравнить правила**. Выберите `e03`, затем `e06`. Правило A проверяет имя программы экспорта. Правило B также проверяет `ParentImage`. Первые два запуска инициировал `Scheduler.exe`, поэтому осталось только третье совпадение.
3. Нажмите **Сохранить тест**. Оставьте три отметки. Тест требует совпадения с `e06` и исключает `e03` и `e04`. Нажмите **Подтвердить и сохранить**. Закройте окно экспорта клавишей **Esc**.
4. Откройте **Тесты → Запустить тест**. Ожидаемый результат — **Пройден · e06**.
5. Разверните **Проверить правку**. Замените `SheetViewer.exe` на `DifferentParent.exe` и нажмите **Проверить черновик**. Тест покажет, какое событие пропустило правило — **Пропущены · e06**.

![Тест обнаружил ошибку в черновике. Пропущены · e06.](docs/screenshots/missed.png)

Нажмите **Вернуть сохранённый текст → Запустить тест**. Снова появится **Пройден · e06**. Правки в черновике не затрагивают сохранённое правило и события. Чтобы повторить проверку, запустите демо из той же папки и откройте **Тесты** в пространстве `demo-third-export`.

## Импорт своих данных

Начните с [синтетического журнала](testdata/held-out/events.jsonl). На GitHub нажмите **Download raw file**, чтобы сохранить файл JSONL. В учебном пространстве нажмите **Импорт → Выберите файл** и укажите `testdata/held-out/events.jsonl`. Оставьте **Blue SOC JSONL** и остальные настройки по умолчанию. Нажмите **Импортировать события**. В новом пространстве откройте **Данные**. Должно быть десять принятых событий и один повтор.

Импортируйте только [журналы](internal/readers/README.md), с которыми вам разрешено работать. В одно пространство Lite можно импортировать до 10 000 событий объёмом до 16 МиБ из одного источника. Для журналов, в которые дописывают строки, есть [файловый коннектор](docs/connector.md).

### Подключение своего сервера

Без приёмника раздел «Серверы» показывает экран подготовки. В Lite приём включается только с параметром `-fleet-listen`. Оставьте консоль на локальном адресе. В `-fleet-host` укажите доступное с сервера имя или частный IP-адрес из сертификата приёмника. В пакет Lite входит приёмник. Агент нужно собрать отдельно из [исходников RC2](https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-source.tar.gz). [Посмотрите, как сохранить каталог данных и подключить сервер](docs/fleet-quickstart.ru.md).

1. Откройте **Серверы**. Если вы в учебном деле, нажмите **Открыть fleet-main** или выберите настроенное пространство приёмника. Нажмите [**Добавить сервер**](docs/screenshots/enrollment.png) и выберите платформу, псевдоним и профиль. Передайте одноразовое приглашение по закрытому каналу в течение десяти минут.
2. На сервере, который вы вправе подключить, [установите и проверьте агент](docs/endpoint-install.md). Перед запуском `run` изучите вывод `run -dry-run` и согласуйте сбор. Minimal передаёт по mTLS идентификатор и состояние устройства. Standard добавляет выбранные процессы и доступные системные показатели.
3. Остановите агент сочетанием **Ctrl+C**. Команда `pause` блокирует сбор и передачу даже после перезапуска. Перед удалением проверьте очередь, отправьте разрешённый остаток и отзовите устройство. Принятые записи останутся на сервере.

## Выбор режима

| Режим | Задача | Хранение и условия |
| --- | --- | --- |
| [Lite](docs/quickstart/README.md) | Разбор дела | SQLite на доверенном компьютере. [Резервная копия Lite](docs/restore.md). |
| [Team](docs/team.md) | Работа в группе | Роли и решения в PostgreSQL. По умолчанию Team использует фиксированный снимок SQLite. [Копия двух баз](docs/team-recovery.md). |
| [Fleet](docs/endpoint-install.md) | Сбор данных | Отдельный приёмник в Lite или Team. |

Для большого реестра устройств Lite поддерживает параметр `-fleet-indexed`.

В режиме **Без ИИ** (No AI) доступны расследования, сравнение правил, тесты и [отчёты](docs/screenshots/report.png). Вопросы по делу проверяли на [локальной Ollama](docs/local-model.md) с `qwen2.5-coder:1.5b`. Для [18 HTTP-адаптеров](docs/AI_MATRIX.md) проверили протоколы на имитаторах. Обращения к внешним каталогам и проверки на синтетических примерах требуют явного разрешения. Эти запросы передают данные провайдеру и могут быть платными. Оборудование, хостинг и сторонние сервисы могут стоить денег.

<details>
<summary>Дополнительно · Две консоли Team на одном хосте</summary>

`make team-fleet` запускает стенд на одном доверенном хосте. Один приёмник, один процесс записи и две консоли с общей проекцией. Посмотрите, как [разрешить конфликт](docs/screenshots/decision-evidence.png), или выполните `make verify-team-fleet` с Docker на ARM64, временной PostgreSQL и Chromium.

Для ручной настройки создайте закрытую папку `../bluesoc-lab` с правами `0700`. Подготовьте в ней каталог `pg` для сокета PostgreSQL, новую базу и [политику доступа](docs/access.md) в `access.json` с правами `0600`. Назначьте администратора и двух разных аналитиков в `fleet-orchid`. Для примера нужны база и пользователь `bluesoc`, порт `15437` и новая проекция SQLite. После `make build` сначала запустите приёмник.

```sh
./bin/bluesoc serve -profile team -team-fleet -db ../bluesoc-lab/projection.db \
  -access ../bluesoc-lab/access.json -pg-socket ../bluesoc-lab/pg -fleet-workspace fleet-orchid \
  -fleet-listen 127.0.0.1:9443 -fleet-dir ../bluesoc-lab/receiver \
  -fleet-rule tests/fleetlab/benign.yml -port 8123
```

На том же компьютере во втором терминале запустите вторую консоль.

```sh
./bin/bluesoc serve -profile team -team-fleet -db ../bluesoc-lab/projection.db \
  -access ../bluesoc-lab/access.json -pg-socket ../bluesoc-lab/pg -fleet-workspace fleet-orchid -port 8125
```

Этот приёмник доступен только на локальной машине. Для отдельного тестового сервера Linux укажите доступный адрес частной сети и соответствующее имя в сертификате. Зарегистрируйте устройство на первой консоли. В профиле Standard первый опрос даёт `process_observed` для уже работающего процесса. [Учебное правило](tests/fleetlab/benign.yml) ожидает `process_start`, поэтому запустите тестовый `sleep` в разрешённом дереве процессов после первого опроса.

Войдите как два аналитика в независимых сеансах на портах 8123 и 8125. Откройте **Мониторинг → Оригинал** для одного события. Между консолями передавайте только фрагмент ссылки, начиная с `#`. Не включайте токен в ссылку.

</details>

<details>
<summary>Дополнительные проверки · Файловый коннектор и локальные комплекты без подписи</summary>

Изолированные проверки используют синтетическую очередь событий и учебные записи Sysmon. Нужен Chromium. Ни одна проверка не запускает коллектор на компьютере.

```sh
make build
node tests/browser/endpoint-live.mjs
node tests/browser/live-operations.mjs
```

В исходниках нет готовых программ. Если у вас уже есть тестовый комплект без подписи, независимо проверьте контрольную сумму архива перед распаковкой. В `public/` на Apple Silicon выполните `LC_ALL=C shasum -a 256 -c SHA256SUMS`. Если все суммы совпали, выполните `./packages/darwin-arm64/bluesoc serve -port 0`. В Linux x64 выполните `sha256sum --status -c SHA256SUMS` и запустите `./packages/linux-amd64/bluesoc serve -port 0` только при коде выхода 0. Для остановки нажмите **Ctrl+C**.

</details>

## Как это работает

```mermaid
flowchart LR
  A[События JSONL] --> B[(Lite · SQLite)] --> C[Оповещения A]
  C --> D[Дело] --> E[Сравнение A и B] --> F[Тест на снимке]
  F --> G[Проверка правки]
```

[API на Go](docs/API.md) обслуживает клиент на React и TypeScript. В тесте сохраняются снимок дела и идентификаторы событий, которые правило должно найти или исключить. Можно [проверить переносимый пакет](internal/bundle/README.md) и повторить тест без интернета. Если Blue SOC отклоняет неоднозначный пакет v1, заново экспортируйте его из исходного пространства.

## Ограничения и участие в проекте

- Движок поддерживает [часть синтаксиса Sigma](internal/detect/MATRIX.md). Одно срабатывание не доказывает компрометацию.
- Ограничьте доступ к консоли. Lite доверяет локальным клиентам. [Приватность](docs/privacy.md) · [Обновление](docs/upgrades.md) · [Решение проблем](docs/troubleshooting.md)
- Team Fleet поддерживает один процесс записи на одном хосте. Для [нагрузочных испытаний](docs/team-load.md) использовали синтетические данные. Перед установкой изучите [ограничения](docs/KNOWN_LIMITATIONS.md) и [результаты проверок](docs/STATUS.md).
- О проблемах безопасности сообщайте по [инструкции для конфиденциальных обращений](SECURITY.md#reporting-a-concern). Не публикуйте подробности в открытых задачах.

**Первый вклад за 15 минут.** В [`internal/detect/detect_test.go`](internal/detect/detect_test.go) добавьте в таблицу проверок `TestMatchSetsAndDebugger` случай запуска `LedgerExport.exe` процессом `SheetViewer.exe.bak`. Проверка родителя должна дать `fail`. Выполните `go test -count=1 -run TestMatchSetsAndDebugger ./internal/detect`.

[Как участвовать](CONTRIBUTING.md) · [Примеры правил](docs/contributing/README.md) · [Изменения](CHANGELOG.md) · [Планы](docs/ROADMAP.md)

Какое правило сложно проверить? Поделитесь обезличенным примером с синтетическими событиями и укажите ожидаемые совпадения.
