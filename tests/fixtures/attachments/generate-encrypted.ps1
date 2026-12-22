# Creates only synthetic password-protected Office fixtures in this directory.
$ErrorActionPreference = 'Stop'
$password = 'fixture-only-password'
$word = $null
$document = $null
$excel = $null
$book = $null
try {
    $word = New-Object -ComObject Word.Application
    $word.Visible = $false
    $word.DisplayAlerts = 0
    $document = $word.Documents.Add()
    $document.Content.Text = 'Synthetic encrypted document'
    $document.SaveAs2((Join-Path $PSScriptRoot 'encrypted.docx'), 16, $false, $password)
    $document.Close(0)
    $document = $null
    $excel = New-Object -ComObject Excel.Application
    $excel.Visible = $false
    $excel.DisplayAlerts = $false
    $book = $excel.Workbooks.Add()
    $book.Worksheets.Item(1).Cells.Item(1,1) = 'Synthetic encrypted workbook'
    $book.SaveAs((Join-Path $PSScriptRoot 'encrypted.xlsx'), 51, $password)
    $book.Close($false)
    $book = $null
} finally {
    if ($document) { $document.Close(0) }
    if ($word) { $word.Quit() }
    if ($book) { $book.Close($false) }
    if ($excel) { $excel.Quit() }
}
