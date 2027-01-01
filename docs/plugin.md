# Zotero plugin

The gotero plugin finds your papers online and adds them to My Publications from inside Zotero. It works in Zotero 10 and 11, and needs no terminal or API key.

My Publications is public on your zotero.org profile.

## Install

Download `gotero.xpi` from the [latest release](https://github.com/aamoghS/gotero/releases/latest).

In Zotero, open Tools, then Plugins. Open the gear menu, choose Install Plugin From File, and pick the file. Zotero updates the plugin by itself.

## Set up

Open the Zotero settings and choose gotero. Give one source or both.

| Setting | Use |
| --- | --- |
| ORCID iD | Your public ORCID record |
| My page URL | Your publications page |
| Family name | Needed with a page. Papers from the page are kept only when an author has this family name. |

Authors are everyone the item lists except editors, series editors, translators, and contributors. Those count only when the item lists nobody else.

Find me searches ORCID by name when you do not know your iD. It fills in your Zotero account name when you are signed in, and you can change it. Pick yourself from the list. The plugin never picks for you.

## Sync

Press Sync now, or choose Tools, then Sync my publications.

The first sync asks before it adds anything. It lists the title, first author, year, and DOI of what it would add, and for a paper your library already has, the library's own title. It also lists papers it will not add because the title is already in the library, and papers marked `Lookup failed, a later sync tries again and adds it`. Cancel is the default button.

Accepting the list accepts the failed lookups too: a later sync adds them if the lookup works. The plugin asks again when you change the ORCID iD, the page, the family name, or the Zotero account. If one of these changes while a sync is running, nothing is added.

Sync automatically runs daily, weekly, or monthly while Zotero is open. It adds newly found papers and shows a notification with up to three of their titles. You can turn it on after your first sync.

## What it adds

For a paper with a DOI, the plugin uses Zotero's identifier lookup. A paper on ORCID without a DOI is added with its title, type, year, and URL. No files are attached. After three failed lookups of a DOI, automatic runs skip it. Sync now still tries.

If your library already has the paper, the plugin adds that item to My Publications instead of making a copy. It finds the item by DOI or arXiv id. A matching title counts only when the two also share an author's family name. When the title is there but the authors cannot be compared, or their names are only similar (Müller and Mueller), nothing is added and the paper is reported as `Same title in library, not added`. If the paper is yours, drag it to My Publications.

The plugin never touches the trash, and does not add a paper again after you remove it from My Publications or delete it. It keeps this record in `gotero.json` in your Zotero data directory, so each computer has its own.

## Sources

From ORCID, the plugin reads the works on your public record. Versions that ORCID groups together count as one paper, and the published version is preferred over a preprint.

From your page, it reads only that one address, and finds these.

- Links to doi.org
- `doi:` followed by a DOI
- `citation_doi` meta tags
- arXiv links and `arXiv:` ids

The page must contain them in its HTML. Content that a script adds later is not seen. The address must use https, or http on localhost. Redirects are not followed, so give the final address. Google Scholar is not supported.

## What is sent

- Your ORCID iD to ORCID
- A name to ORCID, only when you press Search
- A request for your page
- Each DOI to the services that Zotero's identifier lookup uses
- Zotero's check for a new version of the plugin, to github.com

The plugin sends no cookies with its own requests.
