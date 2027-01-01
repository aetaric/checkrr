# Checkrr
Scan your library files for corrupt media and replace the files via sonarr and radarr

[![](https://dcbadge.vercel.app/api/server/dkTfNKbEhJ?style=flat)](https://discord.gg/dkTfNKbEhJ) ![Docker Pulls](https://img.shields.io/docker/pulls/aetaric/checkrr) ![GitHub Downloads (all assets, all releases)](https://img.shields.io/github/downloads/aetaric/checkrr/total) ![GitHub License](https://img.shields.io/github/license/aetaric/checkrr) [![GitHub Release](https://img.shields.io/github/v/release/aetaric/checkrr)](https://github.com/aetaric/checkrr/releases) ![GitHub Release Date](https://img.shields.io/github/release-date/aetaric/checkrr)


## Why does this exist
I've been running a media library since 2013, migrating my library between both servers (I've had 3 so far) and filesystems (ext4 on LVM was a mistake). I've lost whole disks worth of data in the past and my library has had various problems ever since that I have never bothered to fully track down until now. 

Checkrr runs various checks (ffprobe, magic number, mimetype, and file hash on subsequent runs to drastically improve speed) on the path you specify as `checkpath` in the config. 

* If the file passes inspection, the hash is recorded in a bbolt flatfile DB so future runs are insanely fast on large libraries. 
* If the file fails any check checkrr will connect to sonarr and/or radarr for the file, remove it, and request a new version via the correct system (assuming they are enabled... if you don't run either of these, or only want a report, set `process: false` on each arr in the config and see [After a run](#after-a-run) for how to list the bad files.)

## Screenshots
![Idle screenshot](./screenshots/Idle.png?raw=true)
![Running screenshot](./screenshots/Running.png?raw=true)

## Installation and running checkrr
### cli (without package manager)
* Install prerequisite packages via your package manager or by downloading the installer (for windows): ffmpeg
* Make sure ffprobe is in your $PATH var. If you installed from a Linux/macOS package manager, it is. If you are on windows, you'll need to make sure you can run ffprobe from a basic command prompt/powershell.
* Grab a release from the releases page.
* Copy the example config from the repo: `wget https://raw.githubusercontent.com/aetaric/checkrr/main/checkrr.yaml.example -O checkrr.yaml`
* Edit the config in your favorite editor. Make sure you remove any sections you aren't using. (If you aren't using influxdb 1 and/or 2 for example, you should remove the entire stats block from your config.)If you aren't sure what the minimal config file can look like, check https://raw.githubusercontent.com/aetaric/checkrr/main/checkrr.yaml.minimal. 
* To run checkrr as a daemon, use `checkrr -c /path/to/checkrr.yaml`. If you'd like checkrr to run once and then exit (useful for running in your own cron daemon) `checkrr -c /path/to/checkrr.yaml --run-once`.

### docker
YOU MUST CREATE THE CONFIG AND DB FILES BEFORE STARTING. checkrr will complain if these are directories. Docker doesn't know you want to mount a file unless it already exists.

* creating empty db file: `touch checkrr.db`
* creating a config file from the example: `wget https://raw.githubusercontent.com/aetaric/checkrr/main/checkrr.yaml.example -O checkrr.yaml`
_make sure you edit the example config from the defaults. Remove any unused sections._
While editing the example you might want to add path mappings if the path to your media differs from arr services and checkrr.


### debian/ubuntu
```
sudo wget -O /etc/apt/trusted.gpg.d/checkrr.gpg https://repo.checkrr.aetaric.ninja/checkrr.gpg
echo "deb [signed-by=/etc/apt/trusted.gpg.d/checkrr.gpg] https://repo.checkrr.aetaric.ninja/ checkrr main" | sudo tee /etc/apt/sources.list.d/checkrr.list
sudo apt update
sudo apt install checkrr
```

### Running Checkrr
cli as a daemon:
``` checkrr -c /etc/checkrr.yaml ```

cli as a one-off:
``` checkrr -c /etc/checkrr.yaml -o```

docker:
``` docker run -v /path/to/checkrr.yaml:/etc/checkrr.yaml -v /path/to/media:/media -v /path/to/checkrr.db:/checkrr.db aetaric/checkrr:latest ```

compose:
```yaml
---
version: "3"

services:
  checkrr:
    container_name: checkrr
    image: aetaric/checkrr:latest
    volumes:
      - /path/to/checkrr/config/checkrr.yaml:/etc/checkrr.yaml
      - /path/to/checkrr/config/checkrr.db:/checkrr.db
      - /path/to/media/to/scan:/media
    ports:
      - 8585:8585
    restart: on-failure
```

### unRAID using mrslaw's community applications repo
Please note the Additional Requirements on the details screen prior to pressing install. mrslaw has all the commands you need to run there.

## After a run
checkrr prints a table of stats when a run finishes. It's only counts, so a corrupt file and a clean file can look the same there. To see which files are actually bad, you have a few options:

* The Bad Files table in the webui. It has the path, size, estimated runtime, the reason the file failed, and which arr service it was sent to (if any). You need the `webserver` section in your config for this. Please note that the webui goes away when checkrr exits, so it's not much use with `--run-once`.
* The CSV file, if you set `csvfile` in the config. Each line is the path, the service it was sent to (or `unknown` if nothing took it), the size in bytes, the estimated runtime in seconds, and the reason it failed. checkrr appends to this file, so anything that is still bad on the next run will be in there again.
* Notifications. Add `problemdetected` to the `notificationtypes` of whatever service you use.
* egrep the output. This only works if you aren't using any arr services: `checkrr -c /etc/checkrr.yaml -o | egrep "Couldn't find a target|does not have permission"`

The runtime is what ffprobe says the file should be, so a 45 minute episode that is only 100MB is probably an incomplete download. Size or runtime will be blank if checkrr can't tell, which is common for the runtime of badly damaged files.

### What happens to bad files
If the file belongs to an arr service with `process: true`, checkrr tells that service to delete the file and search for a new one. Yes, this deletes the file from your disk. If you set `blocklist: true` on that arr, checkrr will also mark the release as failed so you don't just get the same bad release again.

If none of your arr services handle that path (or they are set to `process: false`), checkrr will only report the file. It won't touch it, you'll need to fix that one yourself. The same goes for files checkrr doesn't have permission to read. Those are never sent to an arr, since a new copy would likely have the same problem. Fix the owner or permissions instead.

If you use `ffmpeg-quick-windows`, you may see files with the reason `suspected bad file at 0:33:37`. Jumping into the middle of a file can make ffmpeg complain even if the file is perfectly fine (`.ts` files are really bad about this), so checkrr only reports these. It will never send them to an arr service. You can open the file at that time and see for yourself, or set `ffmpeg-quick-confirm: true` and let checkrr figure it out. If the full decode also finds a problem, it's treated like any other bad file.

If the reason says `nothing to decode, the file may be cut off`, it's probably an incomplete download. It can also happen when the runtime is wrong, like an mkv where the subtitles run longer than the video, so check it before you delete anything. ffmpeg doesn't always consider a cut off file to be an error, so `ffmpeg-quick-confirm` also compares how much it decoded to how long the audio and video say they are. If more than 5% is missing, you will see `only 1:00:00 of 2:00:00 could be decoded` and checkrr will only report it. Please note that some mp3 files don't store their real runtime, so those can show up here even if they're fine. Some file types (like avi) can also lose the original runtime when they get cut off, and checkrr has no way to notice those.

Entries stay in the Bad Files table until you remove them.Set `autoprune: true` to clear entries when a file is gone, passes the checks, or matches its last good hash. checkrr only cleans up paths it finishes scanning successfully. If it can't read a directory, it skips cleanup for that library root. Removing a row never deletes the file or changes the CSV file.

### What do the checks actually do?
* magic number and mimetype: always on. Makes sure the file is something checkrr recognizes. This won't tell you if a video is corrupt halfway through.
* `ffprobe`: reads the headers and stream info. It's fast and catches things like incomplete downloads, but it doesn't decode the whole file. `removevideo`, `removeaudio`, `removelang`, `removesubtitle`, and `requireaudio` all need this turned on.
* `ffmpeg-quick`: decodes the first `ffmpeg-quick-seconds` seconds of the file and looks for errors. If you set `ffmpeg-quick-windows` to something like 5, checkrr will check 5 spots spread out across the file instead of just the start. You will likely want to lower `ffmpeg-quick-seconds` if you do this, since every spot is that long.
* `ffmpeg-quick-confirm`: if one of those spots looks bad, decode the whole file to make sure. This is slower, but it only happens to files that look bad.
* `ffmpeg-full`: decodes the entire file. This is the most thorough check, but it is very slow on a large library.

If you don't enable any of these, checkrr will default to ffprobe.

The file hash isn't a corruption check. It's only there for speed. Once a file passes, checkrr stores the hash and skips the file on future runs unless the hash changes. This does mean that turning on `ffmpeg-full` later won't recheck files that have already passed.

If you are wondering how this is different from running `ffmpeg -v error` yourself, `ffmpeg-full` does exactly that. checkrr just does it for your whole library on a schedule, skips what it has already checked, and gets the bad files replaced for you.

### What do the stats mean?
* Files Checked: every file checkrr looked at, minus anything you ignore in the config.
* Hash Matches: files that passed on a previous run and haven't changed. These are skipped.
* Hashes Mismatched: files that changed since they last passed. These are checked again.
* Submitted to Sonarr/Radarr/Lidarr: bad files that were sent to that service.
* Video Files and Audio Files: what was checked this run, good or bad.
* Text or Other Files: text, images, and documents. These are skipped.
* Unknown Files: files checkrr couldn't recognize. These are treated as bad.

## Upgrading to 3.1 or newer
checkrr > 3.1 has changed the way arr services are handled. Please review the example config and bring your config into compliance prior to running checkrr. With the 3.1 release checkrr supports having multiple of each arr service. So you could have 3 sonarr instances connected. Each arr config under `arr:` has a `service` key to tell checkrr what service type it is. This can be set to `sonarr`, `radarr`, or `lidarr`. Please note that if you are running on docker, you will likely want to setup path mappings for each service. checkrr will attempt to translate the paths that the arr services see when working with their APIs.

## Upgrading to 3.5 or newer
checkrr > 3.5 has changed the way logging is handled. Please review the example config and bring your config into compliance prior to running checkrr. Generally you can get away with not including a logging section and you will only get a nagging warning about using the default fallback logger. You *do* need to specify a language, as of the time of writing, only en-us is supported, but anyone is free to provide good translations if you happen to be a native or professional speaker. The language option is in the example config.

## Upgrading to 3.7 or newer
You don't need to change your config for checkrr > 3.7, everything new is off by default. Please review the example config if you want to use any of it:

* `blocklist` on each arr service marks the release as failed so the same bad release isn't grabbed again. The download has to still be in that service's history for this to work.
* `problemdetected` is a new notification type. It's sent for any bad file and includes the reason, even if no arr service handles the file. `reacquire` is only sent when one does.
* `bundle` on each notification service sends one summary per notification type at the end of the run instead of one notification per file.
* `ffmpeg-hwaccel`, `ffmpeg-hwaccel-device`, and `ffmpeg-hwaccel-output-format` let ffmpeg use your GPU. `ffmpeg-hwaccel` should be one of: none amf opencl vaapi vdpau vulkan cuda qsv
* `ffmpeg-quick-windows` and `ffmpeg-quick-confirm` let `ffmpeg-quick` check more than just the start of the file. Please note that files that have already passed won't be checked again.
* `removesubtitle` treats videos with embedded subtitles in the formats you list as bad. Set it to `webvtt` if Plex fails to play files with WebVTT subtitles. This won't recheck files that have already passed.

A few things also behave differently than they used to:

* The CSV file has three new columns at the end: size in bytes, estimated runtime in seconds, and the reason. checkrr appends to your existing file, so older lines will still only have two columns. Start a new file if whatever reads it is picky about that.
* The webhook and splunk notifications now include the title and description too, so you get the same message the other services do. `type` and `path` haven't changed. With `bundle` on, the list of files is in the description.
* The Bad Files table in the webui now shows the size and estimated runtime too. They will be blank for files that were recorded before you upgraded.
* Files and folders checkrr can't read due to permissions now show up as bad files with the reason `permission denied`. You may see some new entries after upgrading because of this. They are not sent to your arr services.
* The reason for files that ffprobe can't read is now the actual error from ffprobe instead of `data problem`.
* If ffprobe takes more than 30 seconds on a file, checkrr skips it and tries again next run. It used to count as a bad file.
* Sonarr only searches for the episodes that were in the bad file now, not the entire series.
* Files that ffmpeg can't open or mostly can't decode are now treated as bad. Older versions only logged an error for these, so checkrr may find (and replace) files it missed before.
* checkrr now ignores ffmpeg's `non monotonically increasing dts to muxer` error. It only means a few frames share a timestamp, but older versions treated those files as bad and had your arr services replace them.
* Files that fail an ffmpeg check are now checked again every run. Older versions stored the hash for these as if they had passed, so anything that failed before you upgraded will still be skipped. You can find those in the Bad Files table, or start with a new database if you'd rather have checkrr go through everything again.

## Building
See [CONTRIBUTING.md](CONTRIBUTING.md)

## Contributions
See [CONTRIBUTING.md](CONTRIBUTING.md)

## Security
If you think you have found a security issue with checkrr, see [SECURITY.md](SECURITY.md) for reporting instructions.

## FAQ
### How do I add multiple paths for checkrr to check?
You can specify multiple folders to check via the config file
```yaml
checkrr:
  checkpath:
    - /media/TV_Shows
    - /media/Movies
```
