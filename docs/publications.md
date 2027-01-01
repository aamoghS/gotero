# My Publications

`gotero publications` lists your My Publications. `gotero publications sync` finds your papers online and adds them.

**My Publications is public.** zotero.org shows it on your profile to anyone. Check what will be added with `-dry-run` before the first sync.

Sign in first with [`gotero login`](cli.md#login). It works for personal libraries only.

## Sync with your ORCID iD

```sh
gotero publications sync -orcid 0000-0002-1825-0097 -dry-run
gotero publications sync -orcid 0000-0002-1825-0097
```

The iD can also be the full `https://orcid.org/` address. After a sync the tool remembers it, so later runs need no flag. It remembers it for that library only. Another account, or another Zotero desktop with `-local`, has to give its own.

```sh
gotero publications sync
```

## Find your ORCID iD

Run `gotero publications sync` with no iD saved. The tool searches ORCID for your account name and lists the records.

1. Pick your record, or pick none.
2. The tool prints what it would add.
3. Answer `y` to add the papers.

Many people share a name, so the tool never picks for you. Use `-name "Given Family"` to search for another name. `gotero login` asks before it searches for your account name, and Enter means no.

This needs a terminal. In a script or a scheduled task, give `-orcid`.

## Sync from a web page

```sh
gotero publications sync -url https://example.edu/people/doe -author Doe -dry-run
```

The tool reads that one page and follows no links. It finds DOI links, `doi:` text, citation meta tags and arXiv links.

A page can cite other people's papers, so `-author` is required. A paper from a page is added only when its record has an author with that family name. Editors and translators count only when a work has no author. Capitals and accents do not matter. Someone else with your name still matches, so read the `-dry-run` list first.

Limits:

- The page must be HTML over `http` or `https`, at most 5 MB, with at most 1000 papers.
- JavaScript does not run. A page that builds its list with JavaScript gives nothing, and the command fails.
- The tool obeys `robots.txt`. A page that is blocked or asks for a captcha cannot be read.
- Google Scholar cannot be read. Use ORCID or your own page.

Repeat `-url` for more pages. You can use `-url` and `-orcid` together, and each paper is added once. Both are remembered with `-author` after a sync. Giving `-orcid` or `-url` again replaces what was saved.

## What a sync does

| The paper | Result |
| --- | --- |
| Not in your library | A new item is created in My Publications. |
| In your library | That item is put into My Publications. |
| Already in My Publications | Nothing changes. |
| In the trash | Skipped. |
| Removed from My Publications after an earlier sync | Skipped. |

Papers are matched by DOI. A paper with no DOI is matched by title and year. A preprint and its published version count as one paper, and the published version is preferred.

A title alone does not make an item public. When no DOI ties an item of your library to a paper, the item is marked only if one of its authors has the family name of an author on the paper's DOI record, or your `-author` name. Otherwise the paper is added as a new item. It is skipped when there is no name to compare: the item has no creators, or the paper has no DOI record and you gave no `-author`. It is also skipped when the names are only similar, such as Mueller and Müller, or Berg and van der Berg.

Details come from the DOI record at doi.org. A paper with no DOI gets the title, type, year and link from ORCID.

The tool prints each paper as `added`, `marked`, `already there`, `skipped` or `failed`, with its first author and year, then the totals. For a paper your library already has, these are the details of your item. One failed paper does not stop the others. The exit status is 1 if any paper failed.

The tool remembers the papers it has seen in your library, on this computer. That is how a paper you removed stays removed. To let sync add it again, delete `known` from the [settings file](cli.md#saved-sign-in).

## Keep it synced

```sh
gotero publications sync -every 24h
```

This syncs now and then every 24 hours until you press Ctrl+C. The shortest interval is `1h`. A temporary error is logged and tried again. A refused key ends the command.

To keep syncing after a restart, schedule one run a day instead. Run `gotero publications sync` once by hand first, so that the source is saved.

### Windows Task Scheduler

Run this in Command Prompt. Change the path to where `gotero.exe` is.

```bat
schtasks /Create /SC DAILY /ST 09:00 /TN "gotero publications" /TR "\"%USERPROFILE%\go\bin\gotero.exe\" publications sync"
```

The task runs while you are signed in to Windows. To remove it:

```bat
schtasks /Delete /TN "gotero publications" /F
```

### cron

Run `crontab -e` and add this line.

```text
0 9 * * * $HOME/go/bin/gotero publications sync >> $HOME/gotero-sync.log 2>&1
```

## Through Zotero desktop

Sign in with `gotero login -local`, add `-local`, and keep Zotero open.

```sh
gotero -local publications sync -orcid 0000-0002-1825-0097
```

## What is sent where

ORCID gets your iD or your name, and `gotero login` asks before it sends your name. doi.org and the services it forwards to get the DOIs. A web page you name gets one request. None of them gets your Zotero key.

## From Go

```go
var known []string // rep.Known of the last run, empty the first time
rep, err := c.SyncPublications(ctx, gotero.PublicationOptions{
	ORCID: "0000-0002-1825-0097",
	Known: known,
})
```

Save `rep.Known` and pass it to the next run. Without it, a paper you removed is added again.

[Documentation index](index.md)
