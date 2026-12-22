---
id: fedora-architecture
type: architecture-design
status: draft
title: Архитектура My-Fedora-ISO
parent: fedora-goals
---

## Сборочные пути

Atomic собирает OCI-образ для bootc поверх Universal Blue; образы дисков и ISO производятся из него. Classic дополняет Fedora netinstall-образ Kickstart и локальным payload: Anaconda устанавливает Fedora из сетевых репозиториев и завершает настройку через `%post`.

Оба пути используют общий каталог пакетов и рецептов (`fedora-build`) и доставляют общий файловый слой (`fedora-payload`). Сборка зависит от файлового слоя, но установленные службы не зависят от рабочего каталога сборки. NVIDIA Desktop — отдельный профиль Classic GNOME, не глобальная настройка.
