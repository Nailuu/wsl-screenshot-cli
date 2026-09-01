Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

# Uses pre-compiled .NET Clipboard APIs for change detection instead of a
# runtime-compiled C# class (Add-Type -TypeDefinition). Runtime C# compilation
# requires csc.exe, which EDR products (SentinelOne, CrowdStrike, etc.) block
# as a "living off the land" binary. The pre-compiled APIs work everywhere.
#
# The main loop still pumps messages via DoEvents() so the STA thread stays
# responsive, preventing Explorer/Snipping Tool freezes during OLE/COM
# clipboard operations.

[Console]::Out.WriteLine("READY")
[Console]::Out.Flush()

$readTask = [Console]::In.ReadLineAsync()

while ($true) {
    # Pump Windows messages so other apps' clipboard operations (OLE/COM)
    # don't time out waiting for our STA apartment to respond.
    [System.Windows.Forms.Application]::DoEvents()

    if (-not $readTask.IsCompleted) {
        Start-Sleep -Milliseconds 10
        continue
    }

    $line = $readTask.Result
    if ($line -eq $null -or $line -eq "EXIT") { break }

    if ($line -eq "CHECK") {
        try {
            # Skip if no image on clipboard
            if (-not [System.Windows.Forms.Clipboard]::ContainsImage()) {
                [Console]::Out.WriteLine("NONE")
                [Console]::Out.Flush()
                $readTask = [Console]::In.ReadLineAsync()
                continue
            }

            # Skip clipboard from spreadsheet apps (Excel, Google Sheets, etc.)
            # These apps copy cells as images but also include data formats like
            # CSV, HTML, or XML Spreadsheet that pure screenshots never have.
            $dataObj = [System.Windows.Forms.Clipboard]::GetDataObject()
            if ($dataObj -ne $null) {
                $formats = $dataObj.GetFormats()
                if ($formats -contains "XML Spreadsheet" -or
                    $formats -contains "Csv" -or
                    ($formats -contains "HTML Format" -and [System.Windows.Forms.Clipboard]::ContainsText())) {
                    [Console]::Out.WriteLine("NONE")
                    [Console]::Out.Flush()
                    $readTask = [Console]::In.ReadLineAsync()
                    continue
                }

                # Skip Office object copies (PowerPoint/Word/Visio shapes, pictures,
                # SmartArt). Office puts a bitmap *rendering* on the clipboard next to
                # its native object formats, so a shape copy is indistinguishable from
                # a screenshot by ContainsImage() alone. Enriching it would call
                # SetDataObject($data, $true) below, which replaces the entire clipboard
                # and destroys those native formats -- the shapes then paste back into
                # Office as a single flattened picture that cannot be ungrouped.
                #
                # Wildcards because the native names are version-specific, e.g.
                # "PowerPoint 12.0 Internal Shapes" or "PowerPoint 14.0 Slides Package".
                $officeFormats = @(
                    "Art::GVML ClipFormat",   # Office 2007+ drawing objects, all apps
                    "PowerPoint*",
                    "Microsoft PowerPoint*",
                    "Microsoft Word*",
                    "Microsoft Visio*",
                    "Visio*",
                    "Rich Text Format*"       # Word/Outlook rich content
                )
                $isOfficeObject = $false
                foreach ($fmt in $formats) {
                    foreach ($pattern in $officeFormats) {
                        if ($fmt -like $pattern) { $isOfficeObject = $true; break }
                    }
                    if ($isOfficeObject) { break }
                }
                if ($isOfficeObject) {
                    [Console]::Out.WriteLine("NONE")
                    [Console]::Out.Flush()
                    $readTask = [Console]::In.ReadLineAsync()
                    continue
                }
            }

            # Fingerprint: if clipboard has image + text + file drop, it still
            # holds our previous enriched write (SetImage + SetText + SetFileDropList).
            # Snipping Tool / Win+Shift+S only sets the image format, so the
            # presence of all three means no new capture has arrived.
            if ([System.Windows.Forms.Clipboard]::ContainsText() -and
                [System.Windows.Forms.Clipboard]::ContainsFileDropList()) {
                [Console]::Out.WriteLine("NONE")
                [Console]::Out.Flush()
                $readTask = [Console]::In.ReadLineAsync()
                continue
            }

            # Prefer the clipboard's raw "PNG" format when present. Image editors
            # like Aseprite, GIMP, and browsers place a PNG stream on the clipboard
            # that preserves the alpha channel. Clipboard::GetImage() instead reads
            # the legacy CF_DIB format, which discards alpha and renders transparent
            # pixels as solid black, so it is only used as a fallback (e.g. for the
            # Snipping Tool, which sets no PNG format).
            $bytes = $null
            if ($dataObj -ne $null -and $dataObj.GetDataPresent("PNG")) {
                try {
                    $pngStream = $dataObj.GetData("PNG")
                    if ($pngStream -ne $null) {
                        $copy = New-Object System.IO.MemoryStream
                        try {
                            $pngStream.Position = 0
                            $pngStream.CopyTo($copy)
                            $bytes = $copy.ToArray()
                        } finally {
                            $copy.Dispose()
                            $pngStream.Dispose()
                        }
                    }
                } catch {
                    $bytes = $null
                }
            }

            if ($bytes -ne $null -and $bytes.Length -gt 0) {
                $b64 = [Convert]::ToBase64String($bytes)
                [Console]::Out.WriteLine("IMAGE")
                [Console]::Out.WriteLine($b64)
                [Console]::Out.WriteLine("END")
                [Console]::Out.Flush()
            } else {
                $img = [System.Windows.Forms.Clipboard]::GetImage()
                if ($img -eq $null) {
                    [Console]::Out.WriteLine("NONE")
                    [Console]::Out.Flush()
                } else {
                    try {
                        $ms = New-Object System.IO.MemoryStream
                        $img.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
                        $bytes = $ms.ToArray()
                        $ms.Dispose()
                        $b64 = [Convert]::ToBase64String($bytes)
                        [Console]::Out.WriteLine("IMAGE")
                        [Console]::Out.WriteLine($b64)
                        [Console]::Out.WriteLine("END")
                        [Console]::Out.Flush()
                    } finally {
                        $img.Dispose()
                    }
                }
            }
        } catch {
            [Console]::Out.WriteLine("NONE")
            [Console]::Out.Flush()
        }
    }
    elseif ($line.StartsWith("UPDATE|")) {
        $parts = $line.Split("|")
        $wslPath = $parts[1]
        $winPath = $parts[2]
        try {
            $img = [System.Drawing.Image]::FromFile($winPath)
            try {
                $data = New-Object System.Windows.Forms.DataObject
                $data.SetImage($img)
                $data.SetText($wslPath, [System.Windows.Forms.TextDataFormat]::UnicodeText)

                $files = New-Object System.Collections.Specialized.StringCollection
                [void]$files.Add($winPath)
                $data.SetFileDropList($files)

                [System.Windows.Forms.Clipboard]::SetDataObject($data, $true)
                [Console]::Out.WriteLine("OK")
                [Console]::Out.Flush()
            } finally {
                $img.Dispose()
            }
        } catch {
            [Console]::Out.WriteLine("ERR|" + $_.Exception.Message)
            [Console]::Out.Flush()
        }
    }

    $readTask = [Console]::In.ReadLineAsync()
}
