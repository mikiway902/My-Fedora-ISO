My Fedora 0.1.2 позволяет перенести набор программ на другой компьютер, подготовить установку без сети и продолжить прерванную установку после повторной проверки плана.

### Обновление с 0.1.1

В установленной My Fedora откройте **«Обновления» → «Проверить версию»**. После загрузки нажмите **«Перезапустить и обновить»**. Приложение проверяет подпись и контрольную сумму перед заменой файла.

### Первый запуск

| Система | Intel или AMD, x86-64 | ARM64 |
|---|---|---|
| Linux | [my-fedora-linux-amd64](https://github.com/mikiway902/My-Fedora-ISO/releases/download/my-fedora-v0.1.2/my-fedora-linux-amd64) | [my-fedora-linux-arm64](https://github.com/mikiway902/My-Fedora-ISO/releases/download/my-fedora-v0.1.2/my-fedora-linux-arm64) |
| Windows | [my-fedora-windows-amd64.exe](https://github.com/mikiway902/My-Fedora-ISO/releases/download/my-fedora-v0.1.2/my-fedora-windows-amd64.exe) | [my-fedora-windows-arm64.exe](https://github.com/mikiway902/My-Fedora-ISO/releases/download/my-fedora-v0.1.2/my-fedora-windows-arm64.exe) |

В Linux нужен WebKitGTK, в Windows — WebView2. В Linux x86-64 откройте терминал в папке загрузки и выполните от обычного пользователя

```bash
chmod +x my-fedora-linux-amd64
./my-fedora-linux-amd64
```

Для подготовки профиля в браузере скачайте [my-fedora.html](https://github.com/mikiway902/My-Fedora-ISO/releases/download/my-fedora-v0.1.2/my-fedora.html). Для установки выбранных программ откройте профиль в настольном приложении.

### Что изменилось

- **Профили.** Четыре готовых набора, импорт установленных программ и объединение двух JSON-файлов с выбором приложений и плагинов.
- **Офлайн-установка.** Можно собрать личный набор из поддерживаемых AppImage и пакетов Fedora 45 с зависимостями. Перед установкой проверяются архитектура, контрольные суммы и подписи RPM.
- **Обновления.** Появились докачка файлов, ожидание выхода из занятой программы, история операций и уведомления. Для управляемых AppImage доступен откат при наличии проверенной предыдущей копии.
- **Оборудование.** В новом разделе видны драйверы и состояние Secure Boot. Для поддерживаемых устройств Fedora доступен предварительный просмотр установки недостающих пакетов прошивок.
- **Интерфейс.** Добавлены темы, значки и снимки приложений Flathub, скорость загрузки и оценка оставшегося времени.
- **Каталог.** Compass Canary, Serein, CADCraft, SolidCraft, FigCraft и RuDesktop требуют отдельного выбора. Перед установкой проверьте остальные отмеченные программы.

### Проверки и ограничения

Проверены Fedora 45, Silverblue в KVM, пакетные менеджеры Debian, Ubuntu, Arch и openSUSE. Linux ARM64 проверен в QEMU. Windows x86-64 прошла часть проверок в Wine. Для Windows ARM64 выполнены сборка и статический анализ. Полные испытания на Windows 10 и 11 остаются открытыми.

Для проверки файлов используйте `SHA256SUMS`, `SHA256SUMS.sigstore.json` и [открытый ключ проекта](https://github.com/mikiway902/My-Fedora-ISO/blob/my-fedora-v0.1.2/cosign.pub).

[Инструкция](https://github.com/mikiway902/My-Fedora-ISO/blob/my-fedora-v0.1.2/README.md#my-fedora) · [Отчёт об испытаниях](https://github.com/mikiway902/My-Fedora-ISO/blob/my-fedora-v0.1.2/docs/qa-my-fedora-local.md) · [Изменения с 0.1.1](https://github.com/mikiway902/My-Fedora-ISO/compare/my-fedora-v0.1.1...my-fedora-v0.1.2)
