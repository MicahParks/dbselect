"""Opens a workbook in LibreOffice Calc, does to it what steps.json says, and saves it as Excel's own format or as another."""

import json
import os
import signal
import subprocess
import sys
import time

import uno
from com.sun.star.beans import PropertyValue
from com.sun.star.connection import NoConnectException
from com.sun.star.table import CellRangeAddress

work = sys.argv[1]


def prop(name, value):
    p = PropertyValue()
    p.Name = name
    p.Value = value
    return p


def used(sheet):
    cursor = sheet.createCursor()
    cursor.gotoEndOfUsedArea(False)
    return cursor.RangeAddress


def column(sheet, name):
    for i in range(used(sheet).EndColumn + 1):
        if sheet.getCellByPosition(i, 0).String == name:
            return i
    sys.exit(f"no column {name}")


def run(doc, step):
    sheet = doc.Sheets.getByIndex(0)
    what, args = step[0], step[1:]
    if what == "type":
        # As if typed into the cell: Calc makes of it what it would.
        ref, text = args
        sheet.getCellRangeByName(ref).FormulaLocal = text
    elif what == "clear":
        sheet.getCellRangeByName(args[0]).clearContents(1 | 2 | 4 | 16)
    elif what == "general":
        # The format is taken off, and each value entered again, as "Convert to number" does.
        area = sheet.getCellRangeByName(args[0])
        area.NumberFormat = 0
        for row in range(area.Rows.Count):
            cell = area.getCellByPosition(0, row)
            text = cell.String
            cell.FormulaLocal = ""
            cell.FormulaLocal = text
    elif what == "delete-row":
        sheet.Rows.removeByIndex(args[0] - 1, 1)
    elif what == "insert-row":
        sheet.Rows.insertByIndex(args[0] - 1, 1)
    elif what == "delete-column":
        sheet.Columns.removeByIndex(column(sheet, args[0]), 1)
    elif what == "copy-row":
        area = used(sheet)
        area.StartRow = area.EndRow = args[0] - 1
        area.StartColumn = 0
        to = sheet.getCellByPosition(0, args[1] - 1).CellAddress
        sheet.copyRange(to, area)
    elif what == "move-column":
        end = used(sheet)
        sheet.Columns.insertByIndex(0, 1)
        at = column(sheet, args[0])
        area = CellRangeAddress(end.Sheet, at, 0, at, end.EndRow)
        sheet.moveRange(sheet.getCellByPosition(0, 0).CellAddress, area)
        sheet.Columns.removeByIndex(at, 1)
    elif what == "sort":
        end = used(sheet)
        field = uno.createUnoStruct("com.sun.star.table.TableSortField")
        field.Field = column(sheet, args[0])
        field.IsAscending = args[1]
        fields = uno.Any("[]com.sun.star.table.TableSortField", (field,))
        area = sheet.getCellRangeByPosition(0, 0, end.EndColumn, end.EndRow)
        if len(args) > 2:
            area = sheet.getCellRangeByName(args[2])
        uno.invoke(area, "sort", ((prop("SortFields", fields), prop("ContainsHeader", True)),))
    elif what == "filter":
        end = used(sheet)
        area = sheet.getCellRangeByPosition(0, 0, end.EndColumn, end.EndRow)
        with_header = area.createFilterDescriptor(True)
        with_header.ContainsHeader = True
        entry = uno.createUnoStruct("com.sun.star.sheet.TableFilterField")
        entry.Field = column(sheet, args[0])
        entry.IsNumeric = False
        entry.StringValue = args[1]
        entry.Operator = uno.Enum("com.sun.star.sheet.FilterOperator", "EQUAL")
        with_header.setFilterFields((entry,))
        area.filter(with_header)
    elif what == "sheet":
        doc.Sheets.insertNewByName(args[0], args[1])
        doc.Sheets.getByName(args[0]).getCellByPosition(0, 0).String = "notes"
    else:
        sys.exit(f"no step {what}")


proc = subprocess.Popen(
    ["soffice", "--norestore", "--nologo", "-env:UserInstallation=file:///tmp/edit", "--headless", "--invisible", "--accept=pipe,name=calc;urp;"],
    stdout=subprocess.DEVNULL,
    stderr=subprocess.DEVNULL,
    start_new_session=True,
)
try:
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
    for name, steps in json.load(open(os.path.join(work, "steps.json"))).items():
        doc = desktop.loadComponentFromURL(uno.systemPathToFileUrl(os.path.join(work, "exported.xlsx")), "_blank", 0, (prop("Hidden", True),))
        if doc is None:
            sys.exit("Calc did not open the workbook")
        ext = "xlsx"
        how = []
        for step in steps:
            if step[0] == "as":
                ext = step[1]
            elif step[0] == "password":
                how.append(prop("Password", step[1]))
            else:
                run(doc, step)
        how.append(prop("FilterName", {"xlsx": "Calc MS Excel 2007 XML", "xls": "MS Excel 97", "ods": "calc8"}[ext]))
        doc.storeToURL(uno.systemPathToFileUrl(os.path.join(work, name + "." + ext)), tuple(how))
        doc.close(True)
finally:
    os.killpg(proc.pid, signal.SIGKILL)
    proc.wait()
