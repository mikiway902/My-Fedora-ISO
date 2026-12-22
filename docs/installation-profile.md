# Переносимый профиль Fedora 45

Исходная система: Fedora 45 Workstation, GNOME Shell 51, x86_64.
Это сетевой профиль программ, а не побайтовый клон. Общий набор подключён
к Classic GNOME (оба профиля), Classic driftwm, Atomic GNOME и Atomic driftwm.
Classic получает RPM и dev-tools при установке, Atomic — при сборке образа.
Оба получают Flatpak через сеть после первого запуска. Fedora, RPM Fusion,
Flathub, npm, PyPI и VS Code разрешают свежие совместимые версии из своих
источников. Отдельные vendor RPM, Flatpak bundle и OpenCode используют версии
и SHA256 из репозитория; для обновления этих релизов правятся оба значения.
Настройка мониторов, драйверов и энергопотребления зависит от нового оборудования.

## Два GNOME ISO

| Профиль | Назначение | Файл после успешной сборки |
|---|---|---|
| `generic` | Ноутбук ThinkPad P14s Gen 2 AMD | `output/bootiso/my-fedora-classic-gnome.iso` |
| `desktop-nvidia` | Ryzen 9600X, RTX 4060 8 GB, 32 GB RAM | `output/bootiso/my-fedora-classic-gnome-desktop-nvidia.iso` |

Оба используют обычную Fedora Workstation, Anaconda и dnf5. Разметка остаётся
интерактивной: автоматических `clearpart`, `autopart`, пароля или пользователя нет.
Пользователь создаётся через GNOME Initial Setup; новые пользователи получают
настройки из `/etc/skel`, а GNOME — defaults из dconf.

Desktop-профиль не применяет профили TuneD P14s, пороги заряда, конфигурацию
мониторов ноутбука, его идентификаторы дисков или настройки Windows.
CPU/RAM не требуют особой редакции Fedora. EXPO/6400 MT/s настраивается
в UEFI вручную: стабильность памяти образ гарантировать не может.

## Что перенесено

- Пакеты Fedora из `build_files/packages.sh`: браузер и файловые утилиты,
  инструменты печати/сканирования, Node.js 22, Podman/Compose, GCC/GDB, Java,
  `ripgrep`, Rustup и инструменты разработки. GNOME-приложения и компоненты сеанса — в вариантах GNOME.
- Chrome, ChatGPT, Tailscale, Deadbeef, Sunshine, Happ, PI-Desktop и VS Code;
  приложения устанавливаются начисто. Расширения VS Code ставятся отдельно.
- OpenCode CLI, `rea-agents` и последний патч `kubectl` ветки 1.37 с проверкой
  официального SHA256 ([совместимость с кластерами](https://kubernetes.io/docs/tasks/tools/install-kubectl-linux/)).
- Oh My Pi (`omp`) и CPU-сборка llama.cpp из официальных релизов с SHA256;
  .NET SDK 8 из [канала Microsoft](https://builds.dotnet.microsoft.com/dotnet/release-metadata/8.0/releases.json) с SHA512.
  Модели llama.cpp и настройки инструментов не копируются.
- 87 дистрибутивов из пользовательского Python 3.14 устанавливаются из PyPI
  в отдельное окружение; в `python-requirements.txt` записаны имена, не старые версии.
  `pip` создаётся с venv, а не переносится из старого окружения.
- Все 16 Flatpak из текущего снимка: семь из Flathub, восемь Craft-приложений
  и [Serein](https://github.com/ViceVerse-cz/Serein/releases) — неофициальный клиент Discord из nightly-ветки.
  Версии и SHA256 закреплённых bundle — в `vendor-flatpaks.tsv`.
- Русская локаль, раскладки US/RU, выбранные UI-настройки GNOME и совместимые
  пользовательские расширения. Точный список и хеши:
  [desktop-snapshot.json](desktop-snapshot.json).

Flatpak-приложения появляются не мгновенно: дождитесь завершения
`flatpak-preinstall.service` и проверьте `systemctl status flatpak-preinstall`.

## Что не переносится

Домашний каталог целиком, Git-репозитории/рабочие данные, контейнеры и тома,
виртуальные машины, файлы Documents/Downloads, браузерные профили и cookies,
почта, контакты, Wi-Fi/VPN/прокси-профили, ключи SSH/GPG, keyring, пароли,
OpenCode DB, API/OAuth-токены, облачная авторизация, clipboard/history/cache,
Sunshine pairing, Tailscale machine identity, список серверов Happ.

Не копируются абсолютные пути, `.gitconfig` с именем/почтой, `monitors.xml`,
личные GTK bookmarks, custom launcher-команды, геолокация погоды.
OpenCode skills и специализированные project-level настройки остаются в
исходных проектах и не публикуются как универсальный профиль.

ResourceBuzzLite не заявляет GNOME 51: его принудительное включение и
глобальное отключение проверки совместимости не переносятся.
OnlyOffice, старый PDFCraft RPM, DeepSeek Harness и OmniRoute больше не входят
в набор: они не соответствуют текущему активному составу программ.
Официальный Discord Flatpak удалён на исходной машине и больше не предустанавливается.
RuDesktop и Mathcad 15 исключены по запросу владельца. Уже установленные программы не удаляются.

## Что восстановить вручную

| Что было на исходной Fedora | Что сделать после установки |
|---|---|
| КОМПАС-3D, учебная редакция, ПОЛИНОМ | Получить пакеты и лицензию у ASCON для новой системы. Не переносить конфигурацию личного репозитория и токены в ISO. |
| `opencode-auto.sh` | Восстановить свой пользовательский скрипт из резервной копии. OpenCode CLI поставляется отдельно. |
| Rust toolchain | Rustup установлен как RPM. Запустить `rustup default stable` под своим пользователем; компоненты и пользовательские кэши не копируются. |
| Фирменный плагин HPLIP | Базовый HPLIP установлен. Если конкретная модель запрашивает проприетарный плагин, загрузить его отдельно из официального источника. |
| Гостевые дополнения VM, специфичная прошивка и драйверы | Доверить базовому образу и поставить только подходящие новому оборудованию. NVIDIA-профиль Classic настраивается отдельно. |

Снимок отражает 2 102 записи RPM, в том числе 372 записи, которые DNF считает
установленными явно. Это не число пользовательских приложений: входят Workstation,
основные драйверы, системные инструменты и несколько версий ядра. База и зависимости
разрешаются для целевого образа, а не копируются со старой системы. В Classic
проверяйте `/var/log/my-fedora-install/warnings.log`: запись там означает, что
необязательная установка не завершилась и её надо повторить.

## Сборка

Повторный снимок разрешённых настроек (выполнять **обычным пользователем**):

```bash
python3 build_files/capture-desktop.py
bash build_files/tests/run-tests.sh
```

Для полноценного UEFI ISO `mkksiso` нужны rootful Podman и loop devices.
Не используйте `--skip-mkefiboot`: такой результат не равнозначен проверенному
USB-установщику UEFI.

На Fedora установите недостающие инструменты сборки, если их ещё нет:

```bash
sudo dnf5 install podman xorriso
```

Сборка без `just` (текущие scripts используют rootful контейнер только для remaster):

```bash
VARIANT=gnome HARDWARE_PROFILE=generic bash build_files/build-classic-iso.sh
VARIANT=gnome HARDWARE_PROFILE=desktop-nvidia bash build_files/build-classic-iso.sh
```

Обе команды потребуют `sudo` для контейнера. Они не устанавливают систему
на диск, не записывают флешку, не изменяют разметку и не запускают установщик.

После сборки:

```bash
sha256sum output/bootiso/my-fedora-classic-gnome*.iso
```

Альтернатива: GitHub Actions → **Build classic ISO**, `variant=gnome`,
`hardware_profile=generic` или `desktop-nvidia`.
При push в `main` обе GNOME ISO собираются автоматически; ручной запуск и
еженедельная проверка остальных вариантов сохранены.
Изменения сначала должны попасть в GitHub; локальная подготовка не означает
публикацию образов. Автоматические commit/push не выполняются.

## RTX 4060 и Secure Boot

Desktop-профиль устанавливает akmod NVIDIA из RPM Fusion, генерирует новый
локальный ключ подписи, строит модули для установленных ядер и проверяет их
наличие/подпись до пересборки initramfs. Ошибка драйвера завершает установку
профиля ошибкой, а не выдаётся за успешную установку.

Secure Boot не отключается, ключ ноутбука в ISO не включается.
Если Secure Boot включён, после установки зарегистрируйте **новый ключ ПК**:

```bash
sudo mokutil --sb-state
sudo mokutil --import /etc/pki/akmods/certs/public_key.der
```

Задайте временный пароль, перезагрузитесь и подтвердите Enroll MOK в
MOK Manager, затем перезагрузитесь снова. Если GUI пока не работает,
используйте текстовую консоль Ctrl+Alt+F3.

```bash
mokutil --test-key /etc/pki/akmods/certs/public_key.der
nvidia-smi
```

Те же инструкции устанавливаются в `/usr/share/my-fedora/NVIDIA-SECURE-BOOT.txt`.
При выключенном Secure Boot регистрация MOK обычно не требуется.
Не включайте Secure Boot повторно, пока ключ не зарегистрирован.

## Приёмка на новом устройстве

1. Проверить ISO/SHA256, загрузить через UEFI сначала в VM с пустым диском.
2. Проверить интерактивную разметку и создание нового пользователя.
3. Проверить `/var/log/my-fedora-install/{failures,warnings}.log`.
4. Дождаться Flatpak; проверить приложения, GNOME extensions и их preferences.
5. Авторизовать браузеры/ChatGPT/OpenCode, Happ/Tailscale и Sunshine заново.
6. На ПК проверить `nvidia-smi`, Wayland, аппаратное декодирование, suspend,
   звук и сеть. На другом GPU это не заменяет реальный hardware-тест.

Сборка/структурная проверка ISO не является доказательством успешной установки
в VM или работоспособности драйвера на физической RTX 4060.
