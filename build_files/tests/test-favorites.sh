#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")/../.."
python3 -B - <<'PY'
import json
from datetime import date
from pathlib import Path
from installer import favorites as fav

date.fromisoformat(fav.SNAPSHOT["date"])
assert len(fav.ITEMS) == sum(map(len, fav.GROUPS.values()))
assert fav.MANUAL <= fav.ITEMS.keys()
assert all(key.partition(":")[0] in fav.SOURCES and title for key, title in fav.ITEMS.items())

chromium = "flatpak:org.chromium.Chromium"
assert fav.ITEMS[chromium] == "Chromium" and chromium not in fav.MANUAL
assert [key for key in fav.ITEMS if fav.matches(" CHROMIUM ", "", key)] == [chromium]
assert fav.matches("браузеры", "Браузеры и общение", chromium)
for term in ("firefox", "google chrome", "google-chrome", "com.google.chrome"):
    assert not any(fav.matches(term, "", key) for key in fav.ITEMS)

dsh, pi, code = "rpm:deepseek-harness", "rpm:pi-desktop", "rpm:code"
assert fav.PRESETS.keys() <= fav.ITEMS.keys()
assert len(fav.PRESETS[dsh]) == 13 and len(fav.PRESETS[pi]) == 8
assert fav.matches("better sidebar", "", dsh) and fav.matches("PI.THINKRAIL", "", pi)
assert fav.PRESETS[code].keys() == set(
    Path("system_files/usr/share/my-fedora/vscode-extensions").read_text().splitlines()
)
assert not any(k.startswith("vscode:") for k in fav.ITEMS)
assert fav.ITEMS.keys().isdisjoint(fav.EXTRAS)
assert fav.GROUPS.keys().isdisjoint(fav.EXTRA_GROUPS)
assert len(fav.EXTRAS) >= 100
assert len(fav.EXTRA_GROUPS) >= 12
assert sum(map(len, fav.EXTRA_GROUPS.values())) == len(fav.EXTRAS)
for key, app in fav.EXTRAS.items():
    assert key.startswith("extra:") and all(app[k].strip() for k in ("title", "group", "description"))
    assert isinstance(app.get("linuxX64Only", False), bool)
    assert not app["winget"].startswith("-") and not app["flatpak"].startswith("-")
assert fav.read_profile(fav.export_profile(set(fav.EXTRAS))) == set(fav.EXTRAS)
assert fav.matches("микроконтроллер", "", "extra:arduino")
assert fav.matches("PyCharm", "", "extra:pycharm")
assert "extras" not in json.loads(fav.export_profile(set(fav.ITEMS)))
for field in ("flatpak", "winget"):
    assert len({app[field] for app in fav.EXTRAS.values()}) == len(fav.EXTRAS)
assert all("flatpak:" + app["flatpak"] not in fav.ITEMS for app in fav.EXTRAS.values())
assert fav.matches("чертежи", "", "extra:freecad")
chosen = {"extra:freecad", "extra:obs", pi}
saved = json.loads(fav.export_profile(chosen))
assert saved["selected"] == [pi] and set(saved["extras"]) == chosen - {pi}
assert fav.read_profile(json.dumps(saved)) == chosen
external = chosen | {"flathub:org.kde.kate", "winget:KDE.Kate"}
with_store = json.loads(fav.export_profile(external))
assert sorted(with_store["store"]) == ["flathub:org.kde.kate", "winget:KDE.Kate"]
assert fav.read_profile(json.dumps(with_store)) == external
for bad in (None, {}, [123], ["flathub:--help"], ["winget:one"], ["flathub:org.foo//beta"]):
    try:
        fav.load_profile(json.dumps(saved | {"store": bad}))
    except ValueError:
        continue
    raise AssertionError(bad)
for bad in (None, {}, [pi], ["extra:not-listed"], ["--version"], [123]):
    try:
        fav.load_profile(json.dumps(saved | {"extras": bad}))
    except ValueError:
        continue
    raise AssertionError(bad)
selected = {dsh, code}
data = fav.export_profile(selected, {dsh: {"dsh-pocket"}, pi: {"pi.thinkrail"}, code: set()})
assert json.loads(data)["presets"] == {dsh: ["dsh-pocket"], code: []}
assert fav.load_profile(data) == (selected, {dsh: {"dsh-pocket"}, code: set(), pi: set()})
legacy = {"format": "my-fedora-favorites-v1", "selected": [code, "vscode:sst-dev.opencode"],
          "manual": [dsh]}
assert fav.load_profile(json.dumps(legacy)) == (
    selected, {code: {"sst-dev.opencode"}, dsh: set(), pi: set()}
)
for invalid in (None, {}, {dsh: [], code: [], pi: []}, {dsh: ["pi.thinkrail"], code: []},
                {dsh: ["unknown"], code: []}, {dsh: [{}], code: []}):
    try:
        fav.load_profile(json.dumps(json.loads(data) | {"presets": invalid}))
    except ValueError:
        continue
    raise AssertionError(invalid)

for selected in (set(), {chromium, "local:discord"}, set(fav.ITEMS), set(fav.ITEMS) - {chromium}):
    data = fav.export_profile(selected)
    profile = json.loads(data)
    assert set(profile["manual"]) == selected & fav.MANUAL
    assert set(profile["selected"]) == selected - fav.MANUAL
    assert fav.read_profile(data) == selected

for broken in ({"selected": ["rpm:unknown"]}, {"selected": ["local:mathcad15"]},
               {"manual": [chromium]}, {"format": "unknown"}, {"selected": None}):
    profile = json.loads(fav.export_profile(set()))
    try:
        fav.read_profile(json.dumps(profile | broken))
    except ValueError:
        continue
    raise AssertionError(broken)
print("favorites: OK")
PY
