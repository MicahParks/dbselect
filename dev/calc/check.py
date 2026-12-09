import json
import math
import os
import re
import signal
import subprocess
import sys
import time

import uno
from com.sun.star.beans import PropertyValue
from com.sun.star.connection import NoConnectException

work = sys.argv[1]
sample = os.path.join(work, "sample.xlsx")
want = json.load(open(os.path.join(work, "want.json")))
formats = {2: "DATE", 4: "TIME", 6: "DATETIME", 16: "NUMBER"}
failures = []


def check(what, got, expected):
    ok = got == expected
    print(f"{'ok  ' if ok else 'FAIL'} {what}: {got!r}" + ("" if ok else f", want {expected!r}"))
    if not ok:
        failures.append(what)


def prop(name, value):
    p = PropertyValue()
    p.Name = name
    p.Value = value
    return p


def position(ref):
    letters, row = re.fullmatch(r"([A-Z]+)(\d+)", ref).groups()
    column = 0
    for letter in letters:
        column = column * 26 + ord(letter) - 64
    return column - 1, int(row) - 1


def office(args, profile, env=None):
    return subprocess.Popen(
        ["soffice", "--norestore", "--nologo", f"-env:UserInstallation=file://{profile}", *args],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        start_new_session=True,
        env=env,
    )


def stop(proc):
    os.killpg(proc.pid, signal.SIGKILL)
    proc.wait()


def read_back():
    proc = office(["--headless", "--invisible", "--accept=pipe,name=calc;urp;"], "/tmp/headless")
    local = uno.getComponentContext()
    resolver = local.ServiceManager.createInstanceWithContext("com.sun.star.bridge.UnoUrlResolver", local)
    for _ in range(240):
        try:
            ctx = resolver.resolve("uno:pipe,name=calc;urp;StarOffice.ComponentContext")
            break
        except NoConnectException:
            time.sleep(0.5)
    else:
        sys.exit("soffice did not start")
    desktop = ctx.ServiceManager.createInstanceWithContext("com.sun.star.frame.Desktop", ctx)
    doc = desktop.loadComponentFromURL(uno.systemPathToFileUrl(sample), "_blank", 0, (prop("Hidden", True),))
    if doc is None:
        sys.exit("Calc did not open the sample")
    check("sheets", list(doc.Sheets.ElementNames), [want["sheet"]])
    controller = doc.CurrentController
    check("frozen rows", controller.hasFrozenPanes() and controller.getSplitRow(), 1)
    sheet = doc.Sheets.getByIndex(0)
    columns = rows = 0
    for ref, expected in want["cells"].items():
        column, row = position(ref)
        columns, rows = max(columns, column + 1), max(rows, row + 1)
        cell = sheet.getCellByPosition(column, row)
        got = {"type": cell.Type.value}
        if got["type"] == "VALUE":
            got["format"] = formats.get(doc.NumberFormats.getByKey(cell.NumberFormat).Type & ~1)
            got["value"] = cell.getValue()
            if "value" in expected and math.isclose(got["value"], expected["value"], rel_tol=1e-12, abs_tol=1e-12):
                got["value"] = expected["value"]
        if got["type"] != "EMPTY":
            got["string"] = cell.getString()
        check(ref, got, expected)
        if row == 0:
            check(f"{ref} bold", cell.CharWeight, 150.0)
    area = sheet.getCellRangeByPosition(0, 0, columns - 1, rows - 1)
    for s in want["sorts"]:
        field = uno.createUnoStruct("com.sun.star.table.TableSortField")
        field.Field = s["column"]
        field.IsAscending = True
        fields = uno.Any("[]com.sun.star.table.TableSortField", (field,))
        uno.invoke(area, "sort", ((prop("ContainsHeader", True), prop("SortFields", fields)),))
        name = sheet.getCellByPosition(s["column"], 0).getString()
        got = [sheet.getCellByPosition(s["column"], r).getString() for r in range(1, rows)]
        check(f"sorted by {name}", got, s["strings"])
    doc.close(True)
    stop(proc)


def opened_in_gui(path, shot, env):
    def windows():
        ids = subprocess.run(
            ["xdotool", "search", "--onlyvisible", "--name", "."], capture_output=True, text=True, env=env
        ).stdout.split()
        names = (subprocess.run(["xdotool", "getwindowname", w], capture_output=True, text=True, env=env) for w in ids)
        return sorted(re.sub("\x1b%[G@]", "", n.stdout.strip()) for n in names if n.stdout.strip())

    name = os.path.splitext(os.path.basename(path))[0]
    proc = office(["--calc", path], f"/tmp/gui-{name}", env)
    deadline = time.time() + 120
    while not windows() and time.time() < deadline:
        time.sleep(0.5)
    time.sleep(5)
    seen = windows()
    subprocess.run(["import", "-window", "root", shot], env=env, check=True)
    stop(proc)
    return seen


def gui():
    env = {**os.environ, "DISPLAY": ":99"}
    xvfb = subprocess.Popen(
        ["Xvfb", ":99", "-screen", "0", "1440x900x24", "-nolisten", "tcp"], stderr=subprocess.DEVNULL
    )
    while subprocess.run(["xdotool", "getdisplaygeometry"], capture_output=True, env=env).returncode != 0:
        time.sleep(0.2)
    file = open(sample, "rb").read()
    copy = "/tmp/sample.xlsx"
    open(copy, "wb").write(file)
    seen = opened_in_gui(copy, os.path.join(work, "calc.png"), env)
    check("windows over the sample in Calc", seen, ["sample.xlsx — LibreOffice Calc"])
    broken = "/tmp/truncated.xlsx"
    open(broken, "wb").write(file[:-60])
    seen = opened_in_gui(broken, os.path.join(work, "calc-truncated.png"), env)
    print(f"     a truncated copy's windows: {seen!r}")
    check("a truncated copy prompts", seen != [] and "truncated.xlsx — LibreOffice Calc" not in seen, True)
    xvfb.kill()


read_back()
gui()
if failures:
    sys.exit(f"{len(failures)} failed: {', '.join(failures)}")
