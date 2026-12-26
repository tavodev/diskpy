# diskpy

diskpy is a macOS disk usage analyzer built with Go and [Fyne](https://fyne.io). It shows which files and folders take up space in an interactive treemap and a size-sorted list.

- Browse results while the parallel scan runs.
- See how much space deleting a folder would really free, as APFS copies share their data.
- List the largest files at any depth, or search by name.
- Find folders that developer tools can create again, such as `node_modules`, `DerivedData` and package manager caches, and move the ones you choose to the Trash.
- Compare with an earlier day to see what grew.
- Right-click an entry, or use its **⋯** button, to show it in Finder, open it, copy its path, or move it to the Trash after confirming.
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

The interface is in Spanish. Choose **Abrir carpeta…** to scan a folder or a disk, and **Actualizar** to refresh the one shown. The menu next to it has **Escaneo completo**, which reads it again from scratch, ignoring earlier results, and **Escanear todo el disco**. Click a folder to drill down, or a name in the path at the top to go back up. Above the folder you scanned, that scans the one you choose.

An entry has the same color in the list and in the treemap, and pointing at it in one makes it stand out in the other. diskpy follows the light or dark appearance of macOS.

In the folder picker, click a folder to select it, and double-click it or click its arrow to go inside. **Escanear** scans the selected folder, or the open one if none is selected. The sizes are from the last scan that covers them. The keyboard works too: type to filter, move with the arrow keys and press ⌘↩ to scan.

The tabs above the list change what it shows about the current folder: **Contenido**, **Grandes** for the largest files, **Regenerables** for folders that can be created again, and **Cambios** since an earlier day. Folders with ambiguous names, such as `target` or `dist`, are only listed next to a project file such as `Cargo.toml` or `package.json`, and folders inside apps, hidden folders and `Library` are left alone except for known caches. Check that you can still install or build a project before removing its folders.

diskpy measures allocated file bytes, counts hard-linked data once per scan, and skips symlinks when descending directories. A full scan stays on the selected filesystem. To include protected folders, grant diskpy Full Disk Access in **System Settings → Privacy & Security**. The status line shows how many entries or directories the scan could not read. After granting access, choose **Escaneo completo**, which also appears next to that count: a normal refresh doesn't notice the new permission.

### Size and real space

APFS copies share their data until one of them changes, so a folder with several copies of a file takes up less than the sum of their sizes. Many package managers copy files this way. When it makes a difference, diskpy shows both figures: the size of a folder, counting each copy in full as Finder does, and the most that deleting that folder alone would free. Switch from **Ocupa** to **Libera** to sort the list and draw the treemap by the second one.

Two folders that share all their data free nothing one by one, but do if you delete both. The confirmation for moving entries to the Trash works that out for everything you selected, as it is at that moment, and so does **Calcular espacio real** in the context menu. Space is freed when you empty the Trash, and Time Machine snapshots can hold on to it for longer.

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

[MIT](LICENSE). Dependencies are available under their respective licenses. The app includes the [Inter](https://rsms.me/inter/) typeface, under the [SIL Open Font License](fonts/LICENSE.txt).
