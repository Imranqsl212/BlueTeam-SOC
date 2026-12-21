# Three matches, one regression test

[Watch the 31-second walkthrough](screenshots/case.mp4) · [English subtitles](screenshots/case.en.srt) · [Русские субтитры](screenshots/case.ru.srt) · [Try the case](../README.md#run-the-demo)

## 1. Compare the two rules

[Rule A](../testdata/third-export/rule-a.yml) matches three launches of `LedgerExport.exe`. [Rule B](../testdata/third-export/rule-b.yml) also checks the parent process. Only `e06` matches both conditions. All three original alerts stay in the case.

![Match changes shows three matches for A and one for B. Events e03 and e04 leave the result and e06 stays.](screenshots/comparison.png)

## 2. Check what started the export

Open **Cases → e06 → Raw**. The original event names `SheetViewer.exe` as the parent. The other two exports came from `Scheduler.exe`.

![The selected timeline row and verified original record both show SheetViewer.exe as the parent of e06.](screenshots/raw.png)

## 3. Find the deciding condition

Under **Compare rules**, select `e03`. Its image passes both rules. The `ParentImage` check fails in B. Select `e06` to see both checks pass.

![The condition trace for e03 shows a match for rule A and a failed parent predicate for B.](screenshots/trace.png)

## 4. Save all three expectations

Choose **Save regression → Confirm & save**. Close the export preview with **Esc**. In **Tests**, choose **Run test**. The saved rule should pass.

![The saved test requires e06 and excludes e03 and e04.](screenshots/saved.png)

## 5. Break the draft

Open **Try a revision**. Replace `SheetViewer.exe` with `DifferentParent.exe`, then choose **Test draft**. The test catches a missing match even though the rule still parses.

![The draft misses the required event e06. The edited parent is visible in the rule.](screenshots/missed.png)

## 6. Restore and rerun

Choose **Restore saved rule → Run test**. The same frozen evidence now passes. Editing a draft leaves the active rule and saved test intact.

![The saved rule passes with e06. The draft again checks for SheetViewer.exe.](screenshots/passed.png)

## Record this walkthrough

After [installing the source dependencies](quickstart/README.md#prepare-dependencies), use an installed Chromium browser and FFmpeg with libx264. If Chromium is outside the usual locations, set `BROWSER_PATH` to its executable. Run these commands from the project root.

```sh
make build
node tests/browser/walkthrough.mjs
```

The [script](../tests/browser/walkthrough.mjs) opens only the built-in synthetic case in a fresh browser profile and temporary Lite database. It checks the event, both traces, the three expectations and the failed and restored results before encoding. It crops actual browser captures, adds English titles above the interface and animates a pointer between controls. The video has no audio track.

The script prints a new output directory containing six PNGs, the video, a poster, English and Russian SRT files and an eight-second teaser in MP4 and looping GIF formats. Open the files and check the crops before replacing reviewed media. Fonts, generated IDs and timestamps can vary between runs.
