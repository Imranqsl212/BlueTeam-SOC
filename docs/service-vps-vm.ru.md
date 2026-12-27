# Проверка двух пользовательских служб в чистой Linux-VM

[English](service-vps-vm.md)

Отдельная [проверка команд](../ops/service-vps/README.md) в изолированном
контейнере охватывает обе согласованные команды, SIGTERM, повторный запуск,
mTLS и паузу. Она не подтверждает работу systemd и запуск после перезагрузки
ОС. Для проверки менеджера пользовательских служб используйте VM по шагам ниже.

Нужна одноразовая VM с systemd в роли PID 1, новым непривилегированным
пользователем и работающим менеджером его служб. Сверьте оба комплекта
с архитектурой процессора. Изолируйте сеть, оставьте панель и Fleet на
loopback. Используйте синтетические данные. Передайте файлы и контрольные
суммы вручную через приватный каталог. Подтвердите суммы по независимому
доверенному каналу. Оставьте текущий терминал открытым.

Создайте новый профиль с локальным агентом по
[инструкции для VPS](service-vps.ru.md). Добавьте `site` и `edge` с
маршрутом `/api/orders` по [инструкции для одного сайта](one-site.ru.md).
Подключите **Minimal** по [руководству узла](service-input-agent.ru.md).
До запуска сбора свяжите `linux-health` с тем же сервисом и зарегистрируйте
источник. Остановите фоновую панель. Оставьте агент без запущенного
процесса и без паузы. Пропустите автозапуск. Сохраните структуру домашнего
каталога из инструкций. Остановитесь при любой ошибке, отсутствии шины
пользователя, имеющейся службе Blue SOC или постороннем дополнении.
Проверьте оба файла и сведения об объёме сбора.

```sh
umask 077 &&
test -n "$XDG_RUNTIME_DIR" &&
site="$HOME/bluesoc-data" &&
node="$HOME/bluesoc-node" &&
stage="$HOME/blue-soc-check" &&
units="$XDG_RUNTIME_DIR/systemd/user" &&
cd "$HOME/bluesoc-vps" &&
mkdir -m 700 "$stage" &&
cp blue-soc-vps.service "$stage/" &&
cp "$node/kit/agent.service" "$stage/blue-soc-agent.service" &&
./bluesoc-vps review "$site" &&
"$node/kit/bluesoc-service" review "$node/tools" "$node/device"
```

В копии службы VPS замените `REPLACE_AFTER_REVIEW` на одобренную сумму из
`review`. Токен владельца сюда вводить нельзя. Служба агента уже содержит
`--allow-health`. Подтвердите это разрешение отдельно. Выполните
[статическую проверку](https://manpages.debian.org/bookworm/systemd/systemd-analyze.1.en.html)
и разместите временные копии только в
[каталоге текущего сеанса](https://manpages.debian.org/bookworm/systemd/systemd.unit.5.en.html).

```sh
systemd-analyze --user verify "$stage/blue-soc-vps.service" "$stage/blue-soc-agent.service" &&
mkdir -p "$units" &&
(set -C && cat "$stage/blue-soc-vps.service" > "$units/blue-soc-vps.service") &&
(set -C && cat "$stage/blue-soc-agent.service" > "$units/blue-soc-agent.service") &&
systemctl --user daemon-reload &&
systemctl --user show -p FragmentPath -p DropInPaths blue-soc-vps.service blue-soc-agent.service
```

Сверьте пути с файлами в `$units` и убедитесь, что дополнений нет.
После проверки запустите панель через
[менеджер служб пользователя](https://manpages.debian.org/bookworm/systemd/systemctl.1.en.html).

```sh
systemctl --user start blue-soc-vps.service
```

Дождитесь готовности по `./bluesoc-vps status "$site"` и успешного входа.
Добавьте только синтетическую строку Nginx из инструкции для одного сайта
и отметьте ID события. Отдельно разрешите запуск Minimal.

```sh
systemctl --user start blue-soc-agent.service
```

Дождитесь свежей квитанции устройства в Fleet и соответствующего
`heartbeat` в сервисе. Подтвердите прежний профиль перед перезапуском.

```sh
systemctl --user restart blue-soc-agent.service &&
systemctl --user is-active blue-soc-agent.service
```

Проверьте новую квитанцию того же устройства. Работающий процесс сам по
себе не подтверждает доставку. Дождитесь пустой очереди и поставьте агент
на паузу перед перезапуском Lite.

```sh
"$node/kit/bluesoc-service" pause "$node/tools" "$node/device" &&
"$node/kit/bluesoc-service" status "$node/tools" "$node/device" &&
systemctl --user stop blue-soc-agent.service &&
systemctl --user restart blue-soc-vps.service
```

Проверьте `supervisor=inactive`, `paused=true`, пустую очередь и остановленную
службу агента. Снова войдите в панель. Прежний ID события должен встречаться
один раз. Убедитесь, что после паузы нет новых квитанций о состоянии агента.
Отзовите доступ синтетического устройства в Fleet и остановите панель.

```sh
systemctl --user stop blue-soc-vps.service &&
./bluesoc-vps status "$site"
```

Ожидается `stopped`. Сохраните только архитектуру процессора, суммы
комплектов, состояния служб, счётчики и результаты. Перед удалением VM
вынесите отчёт вручную через приватный каталог. Исключите секреты,
приглашения, пути, ID устройств, журналы и файлы баз данных.

Запишите отдельно результаты **контейнера**, **статической проверки служб**,
**запуска и перезапуска в systemd** и **перезагрузки ОС**. Отметьте
непроведённые проверки как `NOT RUN`. В этом упражнении правила входа
и загрузки ОС сохраняются. Автозапуск после перезагрузки не проверяется.
