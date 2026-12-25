# diskpy

diskpy is a macOS disk usage analyzer built with Go and [Fyne](https://fyne.io). It shows which files and folders take up space in an interactive treemap and a size-sorted list.

- Browse results while the parallel scan runs.
- List the largest files at any depth, or search by name.
- Find folders that developer tools can create again, such as `node_modules`, `DerivedData` and package manager caches, and move the ones you choose to the Trash.
- Compare with an earlier day to see what grew.
- Right-click an entry to show it in Finder, open it, copy its path, or move it to the Trash after confirming.
- Reload previous results from a local cache. When the macOS FSEvents journal is available, diskpy refreshes the directories that changed.

![Contents of a folder as a list and a treemap](docs/contents.png)

![Folders that can be created again, grouped by kind](docs/regenerable.png)

## Build from source

Requirements are macOS 13 Ventura or later, [Go 1.27.5](https://go.dev/dl/) or later, and the Xcode command line tools (`xcode-select --install`).

```sh
git clone https://github.com/tavodev/diskpy.git
cd diskpy
make app
open build/diskpy.app
```

`make app` builds an ad-hoc signed app for the current Mac. macOS may ask for folder access again after a rebuild. To start a scan of a specific directory from the terminal, use `open build/diskpy.app --args /path/to/folder` with diskpy closed.

## Scan a disk or folder

The interface is in Spanish. Choose **Carpeta** to scan a folder or a mounted volume, **Disco** to scan from `/`, and **Escanear** to refresh the selected location. **Escaneo completo** reads it again from scratch, ignoring earlier results. Click a folder to drill down.

The menu above the list changes what it shows about the current folder: its contents, **Archivos más grandes**, **Carpetas regenerables** or **Cambios desde otro día**. Folders with ambiguous names, such as `target` or `dist`, are only listed next to a project file such as `Cargo.toml` or `package.json`, and folders inside apps, hidden folders and `Library` are left alone except for known caches. Check that you can still install or build a project before removing its folders.

diskpy measures allocated file bytes, counts hard-linked data once per scan, and skips symlinks when descending directories. APFS clones each count at full size, so a folder can look bigger than the space it uses. Right-click it and choose **Calcular espacio real** to see how much deleting it would free; the confirmation for moving it to the Trash tells you too. A full scan stays on the selected filesystem. To include protected folders, grant diskpy Full Disk Access in **System Settings → Privacy & Security**. The status line shows how many entries or directories the scan could not read. After granting access, choose **Escaneo completo**, which also appears next to that count: a normal refresh doesn't notice the new permission.

Scan results, including file and directory names, are cached locally in `~/Library/Caches/diskpy`, readable only by you. To compare with earlier days, diskpy also keeps there the names and sizes of entries of 1 MB or more from the first scan of each day: up to 30 days per folder, for 90 days at most. Results for folders not scanned in 90 days are deleted.

## Development

```sh
make test                         # tests with Go's race detector
make check                        # formatting, vet, staticcheck, tests and govulncheck
make test-integration             # also exercises the macOS Trash and FSEvents journal
go run ./cmd/bench -n 3 /path/to/folder
```

The integration tests need access to the local Trash and FSEvents history. For bug reports, include your macOS version, CPU architecture and steps to reproduce. Remove private paths and file names before posting logs or screenshots.

### Releases

Releases are built on a Mac with a **Developer ID Application** certificate. Save the credentials for notarization in the keychain once:

```sh
xcrun notarytool store-credentials diskpy --apple-id you@example.com --team-id TEAMID
```

Then tag the version, and build, sign and notarize it. `make publish` uploads the result to GitHub:

```sh
git tag v1.2.3 && git push origin v1.2.3
export SIGN_IDENTITY="Developer ID Application: Your Name (TEAMID)" NOTARY_PROFILE=diskpy
make release
make publish
```

## License

[MIT](LICENSE). Dependencies are available under their respective licenses.
