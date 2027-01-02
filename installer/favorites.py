#!/usr/bin/env python3
"""Edit a portable selection from the source workstation's favorites."""

import json
import platform
import re
import subprocess
from datetime import date
from pathlib import Path

CATALOG = Path(__file__).with_name("favorites.json")
SNAPSHOT = json.loads(CATALOG.read_text(encoding="utf-8"))
GROUPS = SNAPSHOT["groups"]
ITEMS = {key: title for group in GROUPS.values() for key, title in group.items()}
MANUAL = set(SNAPSHOT["manual"])
PRESETS = SNAPSHOT["presets"]
EXTRAS = SNAPSHOT["extras"]
STORE_ID = re.compile(r"(?:flathub|winget):[A-Za-z0-9_][A-Za-z0-9_+-]*(?:\.[A-Za-z0-9_+-]+)+")
EXTRA_GROUPS = {}
for key, extra in EXTRAS.items():
    EXTRA_GROUPS.setdefault(extra["group"], {})[key] = extra["title"]
SOURCES = {
    "rpm": "RPM", "flatpak": "Flatpak", "npm": "npm",
    "gnome": "GNOME Shell", "local": "Локальное приложение",
    "cli": "Командная строка", "profile": "Набор библиотек",
}


def export_profile(selected, presets=None):
    if presets is None:
        presets = PRESETS
    profile = {
        "format": "my-fedora-favorites-v2",
        "selected": [key for key in ITEMS if key in selected and key not in MANUAL],
        "manual": [key for key in ITEMS if key in selected and key in MANUAL],
        "presets": {
            key: [plugin for plugin in plugins if plugin in presets.get(key, ())]
            for key, plugins in PRESETS.items() if key in selected
        },
    }
    if additions := [key for key in EXTRAS if key in selected]:
        profile["extras"] = additions
    if store := sorted(key for key in selected if STORE_ID.fullmatch(key)):
        profile["store"] = store
    return (json.dumps(profile, indent=2, ensure_ascii=False) + "\n").encode()


def load_profile(data):
    profile = json.loads(data)
    if not isinstance(profile, dict) or profile.get("format") not in (
        "my-fedora-favorites-v1", "my-fedora-favorites-v2"
    ):
        raise ValueError("Неизвестный формат профиля")
    legacy = profile["format"] == "my-fedora-favorites-v1"
    presets = {key: set() for key in PRESETS}
    result = set()
    for field in ("selected", "manual"):
        keys = profile.get(field)
        if not isinstance(keys, list):
            raise ValueError("Отсутствует список программ")
        for key in keys:
            if legacy and field == "selected" and isinstance(key, str) and key.startswith("vscode:"):
                plugin = key.removeprefix("vscode:")
                if plugin in PRESETS["rpm:code"]:
                    presets["rpm:code"].add(plugin)
                    continue
            if not isinstance(key, str) or key not in ITEMS or ((key in MANUAL) != (field == "manual") and key not in SNAPSHOT["formerlyManual"]):
                raise ValueError("Профиль не соответствует каталогу")
            result.add(key)
    if "extras" in profile:
        extras = profile["extras"]
        if legacy or not isinstance(extras, list) or not all(
            isinstance(key, str) and key in EXTRAS for key in extras
        ):
            raise ValueError("Неизвестная программа в расширенном каталоге")
        result.update(extras)
    if "store" in profile:
        store = profile["store"]
        if legacy or not isinstance(store, list) or not all(
            isinstance(key, str) and len(key) <= 208 and STORE_ID.fullmatch(key) for key in store
        ):
            raise ValueError("Неверный идентификатор приложения из магазина")
        result.update(store)
    if not legacy:
        saved = profile.get("presets")
        if not isinstance(saved, dict) or saved.keys() != result & PRESETS.keys():
            raise ValueError("Неверный список приложений с предустановками")
        for key, plugins in saved.items():
            if not isinstance(plugins, list) or not all(
                isinstance(p, str) and p in PRESETS[key] for p in plugins
            ):
                raise ValueError("Неизвестное дополнение")
            presets[key] = set(plugins)
    return result, presets


def read_profile(data):
    return load_profile(data)[0]


def matches(query, group, key):
    query = query.strip().casefold()
    if key in EXTRAS:
        return query in (key + " " + " ".join(map(str, EXTRAS[key].values()))).casefold()
    return query in f"{group} {ITEMS[key]} {key}".casefold() or any(
        query in f"{plugin} {title}".casefold() for plugin, title in PRESETS.get(key, {}).items()
    )


def build_window(app):
    from gi.repository import Adw, Gio, GLib, Gtk

    window = Adw.ApplicationWindow(application=app, title="My Fedora",
                                   default_width=740, default_height=760)
    overlay = Adw.ToastOverlay()
    window.set_content(overlay)
    layout = Adw.ToolbarView()
    overlay.set_child(layout)
    header = Adw.HeaderBar()
    layout.add_top_bar(header)
    open_button = Gtk.Button(icon_name="document-open-symbolic", tooltip_text="Открыть профиль")
    save_button = Gtk.Button(label="Сохранить…", css_classes=["suggested-action"])
    header.pack_start(open_button)
    header.pack_end(save_button)

    intro = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8, margin_top=12,
                    margin_bottom=12, margin_start=16, margin_end=16)
    heading = Gtk.Box(spacing=10)
    heading.append(Gtk.Image(icon_name="starred-symbolic", pixel_size=28,
                             css_classes=["warning"]))
    heading.append(Gtk.Label(label="Избранное", css_classes=["title-1"]))
    extra_tab = Gtk.ToggleButton(label="Ещё программы")
    heading.append(extra_tab)
    browse = Gtk.Button(label="Поиск во Flathub")
    heading.append(browse)
    review = Gtk.Button(label="Установить…", css_classes=["suggested-action"])
    heading.append(review)
    favorites_review = Gtk.Button(label="Установить избранное…", css_classes=["suggested-action"])
    heading.append(favorites_review)
    intro.append(heading)
    stamp = date.fromisoformat(SNAPSHOT["date"]).strftime("%d.%m.%Y")
    description = Gtk.Label(xalign=0, wrap=True, css_classes=["dim-label"])
    intro.append(description)
    search = Gtk.SearchEntry(placeholder_text="Найти программу, категорию или плагин")
    search.set_key_capture_widget(window)
    filters = Gtk.Box(spacing=8)
    category = Gtk.DropDown.new_from_strings(["Все категории", *EXTRA_GROUPS])
    category.set_tooltip_text("Категория дополнительных программ")
    filters.append(category)
    order = Gtk.DropDown.new_from_strings(["По умолчанию", "А → Я", "Я → А"])
    order.set_tooltip_text("Порядок внутри категорий")
    filters.append(order)
    search.set_hexpand(True)
    filters.append(search)
    intro.append(filters)
    layout.add_top_bar(Adw.Clamp(child=intro, maximum_size=720))

    content = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=24,
                      margin_top=12, margin_bottom=24, margin_start=16, margin_end=16)
    scroller = Gtk.ScrolledWindow(child=Adw.Clamp(child=content, maximum_size=720),
                                  hscrollbar_policy=Gtk.PolicyType.NEVER)
    layout.set_content(scroller)
    footer = Gtk.Box(spacing=8, margin_start=16, margin_end=16,
                     margin_top=8, margin_bottom=8)
    count = Gtk.Label(hexpand=True, xalign=0, css_classes=["heading"])
    footer.append(count)
    layout.add_bottom_bar(Adw.Clamp(child=footer, maximum_size=720))

    checks = {}
    switches = {}
    sections = {}
    selected = set(ITEMS) - set(SNAPSHOT.get("optIn", []))

    def update_count():
        scope = EXTRAS if extra_tab.get_active() else ITEMS
        summary = f"Выбрано {len(selected & scope.keys())} из {len(scope)}"
        external = selected - ITEMS.keys() - EXTRAS.keys()
        if extra_tab.get_active() and external:
            summary += f" · Из магазина {len(external)}"
        count.set_label(summary)
        review.set_sensitive(bool(selected - ITEMS.keys()))
        favorites_review.set_sensitive(bool(selected & ITEMS.keys()))

    def current_presets():
        return {key: {p for p, switch in options.items() if switch.get_active()}
                for key, options in switches.items()}

    def show_plan(button):
        arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
        binary = CATALOG.resolve().parents[1] / "output" / "my-fedora" / f"my-fedora-linux-{arch}"
        try:
            if button is favorites_review:
                data = export_profile(selected & ITEMS.keys(), current_presets())
                process = subprocess.Popen([binary, "--favorites"], stdin=subprocess.PIPE)
                with process.stdin:
                    process.stdin.write(data)
                return
            args = ["--store", search.get_text()] if button is browse else ["--extras"]
            subprocess.Popen([binary, *args, *sorted(selected - ITEMS.keys())])
        except OSError:
            overlay.add_toast(Adw.Toast(title="Сначала соберите приложение через bash installer/build.sh"))

    favorites_review.connect("clicked", show_plan)
    review.connect("clicked", show_plan)
    browse.connect("clicked", show_plan)

    def toggle(button, key):
        if button.get_active():
            selected.add(key)
        else:
            selected.discard(key)
        update_count()

    def preset_row(key, name, source, check):
        row = Adw.ExpanderRow(title=name, use_markup=False)
        row.add_prefix(check)
        options = switches[key] = {}

        def summarize(*_args):
            enabled = sum(switch.get_active() for switch in options.values())
            row.set_subtitle(f"{source} · Мои предустановки: {enabled} из {len(options)}")

        def set_all(_button, active):
            for switch in options.values():
                switch.set_active(active)

        actions = Adw.ActionRow(title="Мои предустановки")
        for label, active in (("Включить все", True), ("Выключить все", False)):
            button = Gtk.Button(label=label, valign=Gtk.Align.CENTER)
            button.connect("clicked", set_all, active)
            actions.add_suffix(button)
        row.add_row(actions)
        for plugin, title in PRESETS[key].items():
            switch = Adw.SwitchRow(title=title, subtitle=plugin, active=True, use_markup=False)
            switch.connect("notify::active", summarize)
            options[plugin] = switch
            row.add_row(switch)
        check.bind_property("active", row, "enable-expansion", 0)
        summarize()
        return row

    for title, items in (GROUPS | EXTRA_GROUPS).items():
        group = Adw.PreferencesGroup(title=title)
        content.append(group)
        rows = {}
        sections[title] = group, rows
        for key, name in items.items():
            if key in EXTRAS:
                source = EXTRAS[key]["description"] + " · Flatpak"
                if EXTRAS[key].get("linuxX64Only") and platform.machine() != "x86_64":
                    source += " · Только x86-64"
            else:
                source = SOURCES[key.split(":", 1)[0]]
            if key in MANUAL:
                source += " · Установить вручную"
            check = Gtk.CheckButton(active=key in selected, valign=Gtk.Align.CENTER)
            check.connect("toggled", toggle, key)
            if key in PRESETS:
                row = preset_row(key, name, source, check)
            else:
                row = Adw.ActionRow(title=name, subtitle=source, use_markup=False)
                row.add_prefix(check)
                row.set_activatable_widget(check)
            group.add(row)
            checks[key] = check
            rows[key] = row
    update_count()
    empty = Adw.StatusPage(title="Ничего не найдено", icon_name="edit-find-symbolic",
                           description="Попробуйте другое название.", visible=False)
    content.append(empty)

    def filter_rows(entry):
        query = entry.get_text()
        group_filter = category.get_selected_item().get_string() if category.get_selected() else None
        found = False
        for title, (group, rows) in sections.items():
            show_group = not group_filter or title == group_filter
            for key, row in rows.items():
                row.set_visible(show_group and (key in EXTRAS) == extra_tab.get_active()
                                and matches(query, title, key))
                if key in PRESETS and row.get_enable_expansion() and query.strip():
                    row.set_expanded(row.get_visible())
            visible = any(row.get_visible() for row in rows.values())
            group.set_visible(visible)
            found |= visible
        empty.set_visible(not found)
        scroller.get_vadjustment().set_value(0)

    search.connect("changed", filter_rows)
    category.connect("notify::selected", lambda *_: filter_rows(search))

    def sort_groups(dropdown, _prop):
        direction = dropdown.get_selected()
        for title in EXTRA_GROUPS:
            group, rows = sections[title]
            keys = list(rows)
            if direction:
                keys.sort(key=lambda key: EXTRAS[key]["title"].casefold(), reverse=direction == 2)
            for row in rows.values():
                group.remove(row)
            for key in keys:
                group.add(rows[key])
        filter_rows(search)

    order.connect("notify::selected", sort_groups)

    def switch_tab(button):
        active = button.get_active()
        browse.set_visible(active)
        order.set_visible(active)
        category.set_visible(active)
        category.set_selected(0)
        review.set_visible(active)
        favorites_review.set_visible(not active)
        description.set_label("Установка через Flathub. Подтвердите выбранные программы в окне My Fedora."
                              if active else f"Снимок от {stamp}. Перед установкой проверьте список в окне My Fedora.")
        search.set_text("")
        filter_rows(search)
        update_count()

    extra_tab.connect("toggled", switch_tab)
    switch_tab(extra_tab)

    def select_visible(_button, active):
        for _, rows in sections.values():
            for key, row in rows.items():
                if row.get_visible():
                    checks[key].set_active(active)

    for label, active in (("Выбрать все", True), ("Снять выбор", False)):
        button = Gtk.Button(label=label, tooltip_text="Применить к видимым программам")
        button.connect("clicked", select_visible, active)
        footer.append(button)

    def finish(dialog, result, saving):
        try:
            if saving:
                file = dialog.save_finish(result)
                if file.get_path() and Path(file.get_path()).resolve() == CATALOG.resolve():
                    raise ValueError("Сохраните профиль отдельно от каталога")
                file.replace_contents(export_profile(selected, current_presets()), None, False,
                                      Gio.FileCreateFlags.NONE, None)
                message = "Профиль сохранён"
            else:
                file = dialog.open_finish(result)
                selection, presets = load_profile(file.load_contents(None)[1])
                selected.clear()
                selected.update(selection)
                for key, check in checks.items():
                    check.set_active(key in selection)
                for key, options in switches.items():
                    for plugin, switch in options.items():
                        switch.set_active(plugin in presets[key])
                extra_tab.set_active(bool(selection - ITEMS.keys()))
                category.set_selected(0)
                update_count()
                search.set_text("")
                message = "Профиль открыт"
        except GLib.Error as error:
            if error.matches(Gtk.dialog_error_quark(), Gtk.DialogError.DISMISSED):
                return
            message = error.message
        except (json.JSONDecodeError, UnicodeError):
            message = "Проверьте формат JSON"
        except ValueError as error:
            message = str(error)
        overlay.add_toast(Adw.Toast(title=message, use_markup=False))

    def choose_file(_button, saving):
        dialog = Gtk.FileDialog()
        if saving:
            dialog.set_initial_name("my-fedora.json")
            dialog.save(window, None, finish, True)
        else:
            dialog.open(window, None, finish, False)

    save_button.connect("clicked", choose_file, True)
    open_button.connect("clicked", choose_file, False)
    return window


def main():
    import gi
    gi.require_version("Adw", "1")
    gi.require_version("Gtk", "4.0")
    from gi.repository import Adw

    app = Adw.Application(application_id="io.github.mikiway902.MyFedora")
    app.connect("activate", lambda app: (app.get_active_window() or build_window(app)).present())
    return app.run()


if __name__ == "__main__":
    raise SystemExit(main())
