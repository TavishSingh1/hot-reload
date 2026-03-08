# hotreload

A Go CLI that watches a project tree and automatically rebuilds/restarts a server.

## Features

- Immediate build on startup.
- Recursive project scanning (new/deleted folders handled automatically).
- Debounced change handling to avoid duplicate rebuilds.
- Stale build cancellation when a newer file change arrives.
- Process-tree termination on restart (including child processes).
- Real-time streaming logs using `log/slog`.
- File/dir ignore filtering (`.git`, `node_modules`, temp editor files, build outputs).

## Build

```bash
go build -o ./bin/hotreload ./cmd/hotreload
```

## Usage

```bash
hotreload --root <project-folder> --build "<build-command>" --exec "<run-command>"
```

Example:

```bash
hotreload --root ./testserver --build "go build -o ./bin/testserver ./testserver/cmd/server" --exec "./bin/testserver"
```

## Demo Server

`testserver/` contains a minimal HTTP server used to demonstrate hot reload behavior.

## Convenience Commands

- `make build`
- `make test`
- `make run-demo`
- `powershell -ExecutionPolicy Bypass -File .\scripts\run-demo.ps1`