# 一鍵從 Windows 交叉編譯成 Pterodactyl Linux 靜態執行檔（零依賴、CGO_ENABLED=0）
$env:Path = [System.Environment]::GetEnvironmentVariable("Path","Machine") + ";" + [System.Environment]::GetEnvironmentVariable("Path","User")
New-Item -ItemType Directory -Force -Path "dist" | Out-Null

$env:CGO_ENABLED = "0"
$env:GOOS = "linux"

$env:GOARCH = "amd64"
Write-Host "Building Linux amd64..."
go build -trimpath -ldflags="-s -w" -o "dist/cloud-reader-linux-amd64" .

$env:GOARCH = "arm64"
Write-Host "Building Linux arm64..."
go build -trimpath -ldflags="-s -w" -o "dist/cloud-reader-linux-arm64" .

Write-Host "Done! Output in dist/:"
Get-ChildItem dist | Select-Object Name, @{Name="SizeMB";Expression={[math]::Round($_.Length/1MB, 2)}} | Format-Table -AutoSize
