# The FSS desktop app

- [What it is](#what-it-is)
- [Download and install](#download-and-install)
- [Check your download (optional)](#check-your-download-optional)
- [First run](#first-run)
- [Everyday use](#everyday-use)
- [Where things live](#where-things-live)
- [Troubleshooting](#troubleshooting)

## What it is

The FSS desktop app lets you use FSS without a terminal. You paste the address of a studio, press a button, and the app collects its scenes into a library on your computer. It runs on Windows, macOS and Linux.

The app does its work by running `fss`, the command-line program described in [usage.md](usage.md). It needs fss 1.37.0 or newer. If you do not have fss, take a download that includes it and you install nothing else (on Linux you may need two system libraries, see below). If you already have fss, there are downloads without it.

<!-- screenshot: the Library screen with a few studios listed -->

## Download and install

Open the [releases page](https://github.com/Anastylosis/FSS/releases) and look for the release titled **FSS GUI** followed by a version number, for example "FSS GUI 1.0.0". Its tag starts with `gui/`.

The app has its own releases, separate from fss. They are never shown as the "Latest" release, so the big green "Latest" button on the repository page takes you to fss, not to the app. Use the releases page instead.

Each release has these files. `<version>` is the app version, such as `1.0.0`.

| File | For |
|------|-----|
| `fss-gui-<version>-windows-amd64-setup.exe` | Windows installer. The easiest choice, with or without fss installed. |
| `fss-gui-<version>-windows-amd64.zip` | Windows, no installer. |
| `fss-gui-<version>-darwin-universal.zip` | macOS, Apple silicon and Intel. |
| `fss-gui-<version>-linux-amd64.tar.gz` | Linux, 64-bit Intel/AMD. |
| The same names ending in `-nofss` | The app without fss, for people who already have it. |
| `SHA256SUMS` | Checksums, to check a download. See [below](#check-your-download-optional). |

### With or without fss

**Not sure? Take a file without `-nofss` in its name.** It works on its own.

Take a `-nofss` file if you installed fss yourself, for example with Homebrew, the AUR or a .deb or .rpm package. You then have one copy of fss to keep up to date. The app looks for it on your `PATH` and in the usual install folders, such as Homebrew's. If it finds none, it tells you how to install fss.

A new fss release does not need a new version of the app. You update fss on its own, see [Update fss and the app](#update-fss-and-the-app).

The app is not code-signed. Code-signing certificates cost money, and FSS does not use one. Windows and macOS therefore show a warning the first time you open the app. The warning is about the missing signature, not about anything found in the file. The steps below get you past it. Linux shows no warning.

### Windows

1. Download `fss-gui-<version>-windows-amd64-setup.exe`.
2. Double-click it. Windows shows a blue box titled **Windows protected your PC**. This is SmartScreen, and it appears for any program that is not signed.
3. Click **More info**, then **Run anyway**.
4. Follow the installer. The list of parts has a tick for fss. It is ticked, unless the installer finds an fss in your `PATH`. If an earlier version of the app installed fss, it stays ticked; untick it to remove that copy. The installer works for your user only and does not ask for an administrator password. It adds shortcuts to the Start menu and the desktop.

<!-- screenshot: the SmartScreen "Windows protected your PC" box with "More info" visible -->
<!-- screenshot: the same box after More info, with the "Run anyway" button -->

On Windows 10 the installer also fetches the WebView2 runtime if your computer does not have it. Windows 11 already has it.

SmartScreen asks again for each new version you download.

**Without the installer:** download the `.zip` and unzip it. You get two files, `fss-gui.exe` and `fss.exe`. Keep them in the same folder and open `fss-gui.exe`. The `-nofss` zip has only `fss-gui.exe`. SmartScreen shows the same box, so do the same steps.

### macOS

1. Download `fss-gui-<version>-darwin-universal.zip`. Safari unzips it for you. In other browsers, double-click the zip.
2. Drag **FSS.app** into your **Applications** folder. Do this before you open it. macOS may run an app that is still in Downloads from a temporary, read-only location, which can stop it from working properly. An app in Applications is not affected.
3. Open FSS from Applications. macOS says it cannot verify the app and does not open it. Click **Done** (or **OK**).
4. Open **System Settings**, then **Privacy & Security**. Scroll down to the **Security** section. You see a message that FSS was blocked, with a button **Open Anyway**. Click it, enter your password, and click **Open** when asked.

<!-- screenshot: Privacy & Security with the "Open Anyway" button for FSS -->

You do this once. After that, FSS opens like any other app.

On older versions of macOS, right-clicking the app and choosing **Open** also works. On recent versions it no longer does, so use System Settings.

**If you are comfortable with a terminal,** you can remove the quarantine mark instead. Open Terminal and run:

```bash
xattr -dr com.apple.quarantine /Applications/FSS.app
```

Then open the app as usual.

The first time it starts, the app copies the fss that came with it (if you took the file with fss) to `~/Library/Application Support/FSS/bin/`, so that fss can update itself later without touching the app.

### Linux

1. Download `fss-gui-<version>-linux-amd64.tar.gz`.
2. The archive holds two files (one if you took `-nofss`) with no folder around them, so unpack it into a new folder:

   ```bash
   mkdir fss-gui
   tar xzf fss-gui-<version>-linux-amd64.tar.gz -C fss-gui
   ```

3. Install the libraries the app draws its window with: GTK 4 and WebKitGTK 6.0. The app shows a blank window without WebKitGTK. Most desktops already have GTK 4, and may have WebKitGTK as well.

   | Distribution | Packages |
   |--------------|----------|
   | Debian, Ubuntu | `libgtk-4-1` and `libwebkitgtk-6.0-4` |
   | Fedora | `gtk4` and `webkitgtk6.0` |
   | Arch | `gtk4` and `webkitgtk-6.0` |

   For example, on Debian or Ubuntu:

   ```bash
   sudo apt install libgtk-4-1 libwebkitgtk-6.0-4
   ```

   On other distributions, install GTK 4 and WebKitGTK 6.0 (the build that goes with GTK 4, not the older `webkit2gtk-4.1`) from your package manager.

4. Start the app:

   ```bash
   ./fss-gui/fss-gui
   ```

Keep `fss-gui` and `fss` in the same folder, and keep that folder somewhere you can write to, so fss can update itself.

## Check your download (optional)

You can skip this section. It is for people who want to be sure the file is the one FSS published.

**Checksum.** Download `SHA256SUMS` from the same release and put it next to your download. Each line holds a checksum and a file name.

```bash
# Linux
sha256sum --ignore-missing --check SHA256SUMS
```

On macOS, run `shasum -a 256 <file>` and compare the result with the line for that file in `SHA256SUMS`. On Windows, run `Get-FileHash -Algorithm SHA256 <file>` in PowerShell and compare the same way. The two must match exactly.

**Provenance.** Each file also carries a build attestation from GitHub. It shows which build produced the file. You need the [GitHub CLI](https://cli.github.com/):

```bash
gh attestation verify <file> --repo Anastylosis/FSS
```

A checksum shows that the file arrived intact. The attestation shows that it came from FSS's own build. See [CONTRIBUTING.md](../CONTRIBUTING.md#cutting-a-gui-release) for how releases are built.

## First run

When the app opens, it first looks for fss. It uses the copy that came with the app. If there is none, it looks for `fss` on your `PATH` and in the usual install folders. You can also point it at a copy yourself in Settings.

**You have two copies of fss.** If the app uses the copy it came with and you also installed fss yourself, the app says so once. **Use the installed fss** switches to yours, and then tells you which file you can delete. **Keep the app's copy** leaves things as they are. The app asks only when the installed fss is as new as its own copy or newer, because an older fss cannot open a library that a newer one has upgraded. You can change your answer in Settings, under **The fss program**.

Then it checks your fss settings and decides what to ask.

**You have never used fss.** The app shows **Set up your library**. Click **Set up my library**. The app creates:

- A settings file (`config.yaml`) for fss.
- A library file (a small database). This is your library. It stays on your computer and nothing is sent anywhere.
- An `export` folder next to the database. fss writes a JSON file for each studio here as well, so other programs can read your data.

Where these are is listed in [Where things live](#where-things-live). The **Advanced** section on this screen shows the exact paths on your computer.

<!-- screenshot: the "Set up your library" screen -->

**You already use fss on the command line.** The app does not change your settings behind your back.

- If your settings already turn the database on, the app opens straight to the Library. It shows the studios in that database.
- If they do not, the app asks **Turn on your library?** Choose **Turn on the library (recommended)** to turn it on. This changes one setting, `db`, in your fss config file. It also changes where `fss scrape` saves from the command line: into the database, with files still written as before. Choose **Not now** to leave everything as it is. The Library stays empty until you turn the library on. You can do it later in Settings, under Library settings, with **Turn on…**.
- If you turn the database on and you have studio files in your output folder, the app offers **Bring in your existing studios?** The button **Import** copies them into your library. Your files are not changed. A large library can take several minutes. You can skip this and import later with **Import studio files…** in Settings.

If fss cannot read its settings file, the app says so, and changes nothing. Open the file with **Open the settings file**, fix it, and click **Try again**.

The app has a small settings file of its own, which holds only which fss to use, whether to check for updates, and a few "do not ask again" answers. It never replaces your fss config.

## Everyday use

The sidebar has three places: **Library**, **Add studio** and **Settings**. The bar at the bottom shows the progress of an update and the version of fss in use.

### Add a studio

1. Click **Add studio**.
2. Paste the address of a studio or creator page into **Studio address**. Use the page that lists all of their videos. A site's front page or a search page usually does not work.
3. The app checks the address as you type and tells you what it found.
   - **Supported by** a site name: the address works.
   - **Supported by** a site name, **but check this address**: the address looks like only part of a site. You can still add it with **Add anyway**.
   - **Already in your library**: use **Update now**, or **Open it**.
   - **This site is not supported yet**: click **Copy details** and include them in a [report](#where-to-report-problems).
   - **This site is no longer supported**: there is nothing to add.
4. Click **Add and update now**, or press Enter. The first update starts at once.

The first update of a large studio can take a long time. It is best left to finish.

<!-- screenshot: Add studio with a supported address -->

### Update studios

An update fetches the scenes you do not have yet. It does not start over each time.

- **One studio:** open it from the Library and click **Update this studio**.
- **Several studios:** tick the boxes at the left of the rows in the Library, then click **Update selected**.
- **Everything that is out of date:** click **Update older studios…**, enter a number of days, and click the button that shows how many studios are due. Studios that were not updated in that many days, or never, are updated together in one run.

Only one update runs at a time. A progress panel opens on the right. It shows which studio is being updated, the time so far, the number of new scenes, and one line for each studio. You can close the panel and keep using the app. The bar at the bottom shows **Show details** to open it again.

When an update ends, the panel says what happened. Studios with problems are grouped, with a short hint on what to do. **Copy details** puts the technical text on your clipboard, to paste in a report.

Your saved data is protected. If an update finds no scenes, or far fewer than you have, the app does not overwrite anything. It asks you. **Keep my data** is the safe choice. **Replace anyway** accepts the smaller result and repeats the whole check, so expect about the same wait again.

<!-- screenshot: the update panel while an update runs -->

### Stop an update

Click **Stop** in the panel, then **Stop update** to confirm. **Keep going** closes the question.

- Studios that already finished are saved.
- The studio being updated right now keeps what the update found so far. Nothing it already had is removed.
- Studios that were not started are skipped.
- An update does not carry on from where it stopped. The next one starts again from the beginning.

Stopping can take a few seconds. If fss has not stopped after 15 seconds, the app ends it. The panel then says that fss did not stop in time. What was saved before that stays saved.

### Look at scenes

In the Library, click a studio to see its scenes. Type in **Search titles** to filter by title. Click a column heading, such as **Released**, to sort. Click a scene to open its details: performers, categories, tags, description, the price history, and a link to the web page. In the Library, **Search studios** filters the list of studios, and **Order by** changes the order. Press Ctrl+K (⌘K on macOS) to jump to the search box.

<!-- screenshot: a studio's scenes with the scene details open -->

### Remove studios

1. In the Library, tick one or more studios.
2. Click **Remove from library…**.
3. The app shows what will be removed, with the number of studios and scenes. Nothing is removed until you confirm.
4. Click the red button that names the count, such as **Remove 3 studios**. While it works, the button says **Removing…**.

The tick box **Also delete exported JSON/CSV files** is off by default. Leave it off to keep the files fss wrote for these studios. Turn it on to delete them too.

Removing is not final. The app keeps a backup of what it removed for 30 days. Right after a removal, the Library shows a message with **Undo removal**. You can also use **Undo last removal** later, in Settings under **Danger zone**. Undo brings back studios that are not in the library now. A studio that you added again in the meantime is left as it is, and the result says so under **Details**. **Undo does not bring back exported files.** If you ticked the box, the app warns you first: the files are moved into the removal backup folder and kept there for 30 days, and you can copy them out of it by hand.

You cannot remove studios while an update runs.

<!-- screenshot: the confirmation to remove studios -->

### Clear the library

To remove everything, open **Settings**, go to **Danger zone**, and click **Clear entire library…**. The app makes a backup copy of the database first and tells you how much disk space it needs. If there is too little room, nothing is removed. To confirm, type `DELETE` in capitals and click **Clear library** (it shows the number of studios). As with removing studios, you can undo for 30 days, and exported files are not brought back by Undo if you choose to delete them.

### Settings

- **The fss program:** which fss the app uses, and its version. **Choose a different fss…** lets you pick another copy. **Use automatic detection** goes back to the default.
- **Updates:** see [below](#update-fss-and-the-app).
- **Appearance:** light, dark, or match this computer.
- **Library settings:** the delay between requests (a longer pause is gentler on sites), whether to write **JSON** and **CSV** output files, the database, the output folder, and the settings file. **Open the settings file** opens it in your editor, and **Show in folder** shows where it is. Every change here rewrites only that one line of fss's config file, so the command line sees it too.
- **Danger zone:** **Clear entire library…** and **Undo last removal**.
- **About:** versions and links.

### Update fss and the app

The app checks GitHub for new versions when it starts, and shows **An update is available** if there is one. Nothing is installed unless you click. You can turn the check off in Settings, under **Updates**, with **Check for updates when the app starts**. **Check now** asks right away.

- **fss:** click **Update fss**. The app lets fss update itself and tells you the new version. If your copy of fss belongs to a package manager (Homebrew, a .deb or .rpm package, the AUR or Docker), the app shows the command to run in a terminal and does not run it for you. You cannot update fss while an update of studios runs.
- **The app:** click **Update the app**. It opens the releases page in your browser. Download the new version and install it the same way as the first. Your library and settings are kept, because they are stored outside the app.

## Where things live

| What | Linux | macOS | Windows |
|------|-------|-------|---------|
| fss config file | `~/.config/fss/config.yaml` | `~/Library/Application Support/fss/config.yaml` | `%APPDATA%\fss\config.yaml` |
| Library database (default) | `~/.local/share/fss/fss.db` | `~/Library/Application Support/fss/fss.db` | `%LOCALAPPDATA%\fss\fss.db` |
| Exported JSON/CSV files (set up by the app) | `~/.local/share/fss/export` | `~/Library/Application Support/fss/export` | `%LOCALAPPDATA%\fss\export` |
| Removal backups (kept 30 days) | `~/.local/share/fss/forgotten` | `~/Library/Application Support/fss/forgotten` | `%LOCALAPPDATA%\fss\forgotten` |
| The app's own settings | `~/.config/fss-gui/settings.json` | `~/Library/Application Support/fss-gui/settings.json` | `%APPDATA%\fss-gui\settings.json` |

The app and the command line share the first four rows. A studio you add in the app is there when you run `fss` in a terminal, and the other way round.

Notes:

- The exact paths for your computer are in **Settings**, under **Library settings**. If you moved the database or the output folder in your config file, those rows show your choice, not the table.
- If you already had an fss config before using the app, the exported files go wherever its `out_dir` points. A relative `out_dir`, such as `.`, depends on the folder fss is started from, so the app asks you to choose a fixed folder (see [Exported files need a folder](#exported-files-need-a-folder)). The app itself runs fss from your home folder.
- Each removal makes a folder named after the date and time inside `forgotten`. fss deletes backups older than 30 days the next time something is removed.
- On macOS, the copy of fss that the app uses is at `~/Library/Application Support/FSS/bin/fss`. On Windows and Linux, the app uses the `fss` next to it. A `-nofss` download uses the fss you installed.

Uninstalling the app does not remove your library or settings. To remove those too, delete the folders above.

The config file and the database are described in [usage.md](usage.md#config-file) and [storage.md](storage.md).

## Troubleshooting

### "FSS needs a newer fss"

The app needs fss 1.37.0 or newer, and the copy it found is older. This happens when the app finds an old `fss` on your computer, or when you chose one yourself. Click **Update fss** to let fss update itself. If your fss was installed by a package manager, the app shows the command to run. You can also click **Choose a different fss…** and pick the `fss` that came with the app: it is in the app's folder on Windows and Linux, and at `~/Library/Application Support/FSS/bin/fss` on macOS.

### "FSS needs the fss program" (fss not found)

The app could not find fss. The screen shows how to install it on your system. When that is done, click **Check again**. If you changed your `PATH` on Windows, close the app and open it again instead.

If you have fss somewhere else, click **Choose fss…** and pick the file named `fss` (`fss.exe` on Windows). If you used a zip or tar.gz that includes fss, check that `fss` is in the same folder as `fss-gui`. If you chose a copy earlier and moved or deleted it, the screen says so, and **Check again** looks for another one. **Get fss** opens the download page.

### "This app is older than your fss"

The fss on your computer is newer than the app understands. Click **Get the latest app** and install the new version.

### A blank window on Linux

WebKitGTK 6.0 is missing, or it is the wrong version. Install the packages in the [Linux table](#linux). The app needs the GTK 4 build, `webkitgtk-6.0`, and not the older `webkit2gtk-4.1`. Start the app from a terminal (`./fss-gui`) to see any error it prints.

### "FSS is damaged and can't be opened" on macOS

The app is not damaged. macOS shows this for an unsigned app that came from the internet. Move **FSS.app** to Applications, then follow the steps for [macOS](#macos): **Open Anyway** in Privacy & Security, or in Terminal:

```bash
xattr -dr com.apple.quarantine /Applications/FSS.app
```

### Windows says "Windows protected your PC"

Click **More info**, then **Run anyway**. See [Windows](#windows).

### An update will not stop

Click **Stop** and wait. The panel shows **Stopping…** and the app waits up to 15 seconds for fss to finish cleanly. After that, the app ends fss itself and the panel says so. If the panel does not change after a minute, close the app. Nothing that was saved is lost. Studios that were saved before you stopped stay saved. If the window stops responding while fss works and you try to close it, a plain system dialog asks after a few seconds whether to quit anyway; fss is stopped when you say yes. If an fss process is still running in your task manager, end it there.

### The Library is empty

If it says **Your library is not set up yet**, your fss settings do not turn the library on. Click **Set up the library…**, or open **Settings**, and under **Library settings**, next to **Database**, click **Turn on…**. If you have studio files from the command line, use **Import studio files…** afterwards.

### Exported files need a folder

The app shows **Exported files need a folder** when your fss settings have no `out_dir`, or one that is not a full path, such as `.`. Such a folder depends on where fss is started, which for an app can be anywhere. Until you choose one, the app pauses what depends on it: updates that write files, importing studio files, and the option to delete exported files. Everything else keeps working.

A `db:` path that is not a full path, such as `db: fss.db`, is held the same way, and so is the library itself: the app shows **The library path is not complete** and pauses updates, importing, removing and the library list, because it cannot tell which folder the path means. Set `db` to a full path in the settings file (**Settings** has the button to open it).

Click **Choose folder…** and pick a folder, or click **Use the suggested folder** for the `export` folder next to your library. The app saves it with `fss config set out_dir` and reads it back. You can change it later in Settings, under **Library settings**, with **Choose folder…**. Studio files that already sit in an older folder stay there. To bring them in, choose that folder, then use **Import studio files…**.

### Where to report problems

Open an issue on the [FSS repository](https://github.com/Anastylosis/FSS/issues). Say which system you use, which version of the app and of fss (both are under **About** in Settings), and what you clicked. If an error has a **Details** section, open it and paste its text. If the app said a site is not supported, include the address and the text from **Copy details**.
