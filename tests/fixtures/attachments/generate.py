"""Generate synthetic attachment fixtures with xlwt, openpyxl, Pillow,
python-docx, python-pptx and reportlab. No user files are read."""
from pathlib import Path
from datetime import datetime
from PIL import Image, ImageDraw, ImageFont
from docx import Document
from pptx import Presentation
from openpyxl import Workbook
import xlwt
from reportlab.pdfgen import canvas

out = Path(__file__).parent
font = ImageFont.truetype(r"C:\Windows\Fonts\msyh.ttc", 32)
def picture(text):
    im = Image.new("RGB", (900, 220), "white")
    ImageDraw.Draw(im).text((25, 65), text, font=font, fill="black")
    return im

picture("修改意见：先试点再推广").save(out / "notes.png")
picture("修改意见：先试点再推广").save(out / "notes.jpg", quality=90)
picture("修改意见：先试点再推广").save(out / "notes.webp")
Image.new("RGB", (300, 200), "#aaa").save(out / "no-text.png")
picture("扫描首页 SCAN-FIRST").save(out / "scan.pdf", save_all=True,
                                     append_images=[picture("扫描末页 SCAN-LAST")])

doc = Document()
doc.add_paragraph("WORD-FIRST 项目说明")
table = doc.add_table(rows=2, cols=2)
for row, values in zip(table.rows, [["项目", "金额"], ["试点", "12.5 万元"]]):
    for cell, value in zip(row.cells, values): cell.text = value
doc.add_paragraph("WORD-LAST 结束")
doc.save(out / "report.docx")
doc.add_picture(str(out / "notes.png"))
doc.save(out / "mixed.docx")

prs = Presentation()
for title in ["PPT-FIRST 下月上线", "PPT-LAST 完成试点"]:
    slide = prs.slides.add_slide(prs.slide_layouts[1])
    slide.shapes.title.text = title
prs.save(out / "plan.pptx")
pdf = canvas.Canvas(str(out / "text.pdf"))
pdf.drawString(50, 760, "PDF-FIRST launch next month")
pdf.showPage()
pdf.drawString(50, 760, "PDF-LAST pilot first")
pdf.save()

wb = Workbook()
ws = wb.active
ws.title = "华东"
ws.append(["商品", "编号", "金额（万元）", "比例", "日期", "差额", "空值", "公式"])
ws.append(["设备", "00123", 12.5, .25, datetime(2026, 12, 18), -3, None, "=1+1"])
ws["D2"].number_format = "0%"
ws["E2"].number_format = "yyyy-mm-dd"
ws.merge_cells("J1:K1")
ws["J1"] = "单位（万元）"
ws["J2"] = 0
ws["K2"] = 2
ws["I2"] = "='[external.xlsx]Sheet1'!A1"
ws2 = wb.create_sheet("华西")
ws2.append(["商品", "金额（万元）"])
ws2.append(["设备", 18.8])
hidden = wb.create_sheet("隐藏")
hidden.append(["秘密", 99999])
hidden.sheet_state = "hidden"
wb.save(out / "sales.xlsx")

book = xlwt.Workbook()
for name, price in [("华东", 12.5), ("华西", 18.8)]:
    sheet = book.add_sheet(name)
    for col, v in enumerate(["商品", "编号", "金额（万元）", "比例", "日期", "差额", "空值", "公式"]):
        sheet.write(0, col, v)
    for col, v in enumerate(["设备", "00123", price, .25, datetime(2026, 12, 18), -3]):
        style = xlwt.easyxf(num_format_str="0%") if col == 3 else (
            xlwt.easyxf(num_format_str="yyyy-mm-dd") if col == 4 else xlwt.Style.default_style)
        sheet.write(1, col, v, style)
    sheet.write(1, 7, xlwt.Formula("1+1"))
    sheet.write_merge(0, 0, 9, 10, "单位（万元）")
    sheet.write(1, 9, 0)
    sheet.write(1, 10, 2)
sheet = book.add_sheet("隐藏")
sheet.write(0, 0, "秘密")
sheet.visibility = 1
book.save(str(out / "sales.xls"))
(out / "notes.md").write_text("# 项目说明\n\n首段事实。\n\n末段事实。", encoding="utf-8")
(out / "notes.txt").write_text("首段事实。\n\n末段事实。", encoding="utf-8-sig")
