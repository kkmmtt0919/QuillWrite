$ErrorActionPreference = 'Stop'
$destination = $PSScriptRoot
$word = $null
$doc = $null
$power = $null
$deck = $null
try {
    $word = New-Object -ComObject Word.Application
    $word.Visible = $false
    $word.DisplayAlerts = 0
    $doc = $word.Documents.Add()
    $doc.Content.Text = "DOC-FIRST 项目说明`r`nDOC-LAST 完成试点"
    $doc.SaveAs2((Join-Path $destination 'report.doc'), 0)
    $doc.Close(0)
    $doc = $null
    $word.Quit()
    $word = $null
    $power = New-Object -ComObject PowerPoint.Application
    $power.DisplayAlerts = 1
    $deck = $power.Presentations.Add(0)
    foreach ($title in @('PPT-FIRST 下月上线', 'PPT-LAST 完成试点')) {
        $slide = $deck.Slides.Add($deck.Slides.Count + 1, 2)
        $slide.Shapes.Title.TextFrame.TextRange.Text = $title
    }
    $deck.SaveAs((Join-Path $destination 'plan.ppt'), 1)
} finally {
    if ($deck) { $deck.Close() }
    if ($power -and $power.Presentations.Count -eq 0) { $power.Quit() }
    if ($doc) { $doc.Close(0) }
    if ($word -and $word.Documents.Count -eq 0) { $word.Quit() }
}
