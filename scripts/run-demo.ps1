$ErrorActionPreference = "Stop"

go build -o .\bin\hotreload.exe .\cmd\hotreload

.\bin\hotreload.exe `
  --root .\testserver `
  --build "go build -o .\bin\testserver.exe .\testserver\cmd\server" `
  --exec ".\bin\testserver.exe"

