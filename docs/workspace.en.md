# Workspace guide

[简体中文](workspace.md) · [English documentation](../README.en.md#documentation)

The first account you create is the workspace administrator. Each instance runs one workspace. Teams can organize spaces by department, project or type of material.

## Language

English is the initial default for new workspaces and upgrades without a saved language. Knovia also offers Simplified Chinese (简体中文) and Traditional Chinese (繁體中文).

- Administrators can choose the default during setup or under **Settings → System → System settings → Language settings**. Select **Default language** and click **Save default language**. This applies to visitors and members who follow the workspace default.
- Under **Settings → Account → Preferences → Interface language**, choose a language and click **Save preferences**. This changes only your own account across devices, even if you are an administrator.
- Choose **Workspace default** to follow the administrator’s setting. The current language appears in parentheses, as in **Workspace default (English)**. Your device and browser language settings have no effect on this choice.
- When the default changes, members who follow it see the new language on returning to the workspace home page, a page in reading mode or Preferences. If you are editing or have unsaved changes, save your work before refreshing the page. Page content, names and comments stay as written.

## Home and space navigation

Open **Home → My spaces** to switch the overview and document tree together. Your three most visited spaces appear first, with the most recent visit breaking ties. Reloading or changing pages within a space does not count as a new visit. Use **All** to search your other spaces. Browsing **Discover spaces** and **Invitations** keeps the current space selected.

- On desktop, the overview shows permitted shortcuts for settings, import, export, space attachments and trash. Open **More** to step down, leave or request deletion. On phones, open **Space actions** beside the name.
- While reading a document, use the same commands from **⋯** beside the space name in the sidebar.
- Track and withdraw pending requests under **Discover spaces**. Accept or decline membership and management invitations under **Invitations**. New members with no spaces see pending invitations first.

### Finding and cleaning up attachments

Open **Space attachments** to search by file or page name, sort by size, or filter by file issues, page content, history and reviews. Select a page name to open the page. A history link opens the latest saved version that includes the attachment. Members see files they can download with at least one visible reference. Space administrators can also see trash and unused files.

Select a file name to preview it in the list. Select it again to collapse it. Switching files closes the previous preview and stops playback. Use **View original** to open an image in a new tab or window. Choose **Enlarge preview** for supported documents, audio, video and archive listings.

Removing a link from a page can leave references in saved versions. Space administrators can still view history in the trash. Permanently deleting a page removes its history.

Space administrators can remove one unused file or select **Clean up unused attachments** to include all files matching the current search and filters including results you have yet to scroll to. Check for unsaved edits using the files and review the list before confirming permanent deletion. Cleanup bypasses the trash. The server rechecks content, history, trash, review drafts and review records across all spaces. If any selected file has gained a reference, the whole operation stops.

### Storage in a space

Space administrators can expand **Breakdown** or **By user** in the overview. The totals already include trash. Previous members retain their usage. Documents, history and files without a known owner appear under **Shared and unattributed**.

Use **Space settings → Members and usage** to search for a member and check their role, usage and quota source. Select **Manage** in their row to invite them to co-manage, cancel that invitation, remove the member or block them from rejoining. Handle new members under **Requests and invitations**.

Select **Settings** on the **Default storage quota per member** card to change the default. To set an override, select **Manage → Set storage quota** in the member’s row. **Inherit from space** clears the override. **Unlimited in this space** lifts just the local limit. Review the affected quotas and projected overages before saving. Reducing a quota preserves existing data and prevents further growth while over quota.

After the workspace model passes its test, the table shows today's AI calls per member. A token column appears if the model reports usage. Select a column heading to sort by usage. A warning appears at 80% of a limit and changes to a limit reached message at 100%.

Select **Settings** on the **Default AI quota per member** card to set daily limits for members who inherit the space default. Under **Manage → Set AI quota**, choose **Use space default**, **Custom**, **Unlimited** or **Disable AI**. Disabling AI excludes this space's content from that member's answers. Members can check their own usage and limits by space under **Profile → My AI usage**.

**Profile** also shows your overall personal storage quota and your current space allowance. Creating another space leaves your overall personal quota unchanged.

## Members and permissions

Workspace administrators invite colleagues, change roles and disable accounts under **Settings → Workspace → Members**. Lists show a line through the name of a disabled account. The line disappears when you re-enable the account. To let people sign up themselves, see [Registration](notifications.en.md#registration).

| Role | Responsibilities |
| --- | --- |
| Workspace administrator | Members, groups, registration, mail, space statistics, quotas, whole-space deletion and space trash |
| Space administrator | Admission, membership, co-administrator invitations, permission sets, page grants, sharing and page trash |
| Space member | Read or edit documents according to page permissions and request space deletion |

### Who can create spaces

**Settings → System → System settings → Space creation permissions** sets the default for regular members. Workspace administrators can always create spaces.

Under **Settings → Workspace → Members → Manage**, allow or deny creation for an individual. Select **Use workspace default** to remove the override. A branch icon in the members list indicates inheritance and shows the current decision. Promoting a member to administrator preserves the override for when they return to the member role.

Changing creation permissions leaves existing spaces intact. The creator becomes the first space administrator and can invite one other member to co-manage the space. Their authority starts on acceptance. Either can then step down. The last administrator must fill the other seat first. With no active administrator, the space pauses writes and admissions.

### Joining and leaving a space

New spaces start private with read-only page access and external sharing turned off. The space type controls admission. Page permissions control what members can do after joining.

- Members can join an **open** space from the space directory. New accounts are never enrolled automatically.
- A **discoverable space requiring approval** lets users apply and withdraw their applications. Space administrators decide requests.
- A **private** space is hidden from the directory. Members join by accepting a space administrator’s invitation.

Ordinary members can leave at any time. Workspace administrators need membership and the relevant permissions to read internal pages. Their administration view shows metadata including private space names, administrators and usage. It provides no access to page content or administrator appointments. Administrator-initiated password resets require mail delivery to the account holder.

### Who can see a page

Space administrators manage pages in their space. For ordinary members, Knovia checks individual grants, then group grants, then the page default. If none match, it repeats this process on each ancestor and finally uses the space default. Individual and group grants apply on pages only.

For ordinary members, the space default determines who can create top-level pages. Creating subpages requires creation permission on the parent. For example, a member in a read-only space can add subpages within a chapter they can edit.

- **No access** hides the page. **Read only** includes history, downloads and export. **Can edit** adds commenting, editing, page creation and sharing when enabled for the space.
- Workspace administrators maintain groups. If any matching group at a level uses a preset, only the highest matching preset applies, with edit above read and read above no access. If all matching grants use custom sets, their operations are combined.
- Space administrators define custom sets for their space. Deleting a set removes its grants and access is recalculated from remaining rules. A space default referencing the deleted set becomes no access.

### Requesting page access

The **Request edit access** action is available to readers without editing rights when the page is active and a space manager can process the request. Archiving pauses editing and preserves existing grants. You can keep using the permissions dialog when another member edits the text.

If your access changes from a page default to an individual grant, the dialog updates when the next revision arrives. Reopen **My permissions** to check immediately. When switching pages, wait for the new page to open before checking your permissions or requesting edit access.

- If a colleague sends you an internal link you cannot open, sign in, select **Request read access** and describe what you need. Only eligible requests from current space members reach space administrators. Ask for an invitation if you have yet to join a private space.
- To edit a page you can already read, choose **More → My permissions → Request edit access**. On a narrow screen, open the reading section of **More** first. You do not need comment permission. Under **My permissions → Access requests**, you can check your edit requests for the current page or withdraw a pending request.
- A request expires after seven days. You can withdraw it before a decision. Duplicate pending requests are combined. Each account can submit up to ten times per minute. The seven days apply to the **pending request**. Once granted, access follows the page permissions.
- Hidden, deleted, missing and out-of-space targets return the same acknowledgement. It confirms receipt only. To withdraw a read request, reopen the original link and select **Request read access → Withdraw request**. Withdrawal also has a generic acknowledgement. A decision notification can take you to the page once you have read access.

Space administrators can open the request from the inbox or choose **More → Access requests** on the page. Check the applicant's purpose and permissions at submission and at present. Choose **Preview access** to review the individual grant, new operations, inherited changes and impact on sharing. Give a reason to approve or decline. Preview again if the permissions or affected pages have changed.

For example, an on-call engineer requests access to a release manual. The rollback guide and post-release checklist inherit permissions from the manual. The administrator can see all three pages before approving. The **Read only** preset includes history, download and export. To limit access to reading the current text, first create a custom set that allows only reading. To keep child pages private, change their inheritance before previewing again.

See the sample [request](images/access-read.png), [grant preview](images/access-approval.png) and [result](images/access-result.png) in Chinese. Administrators can enable **Page access request awaiting review** under **Settings → Account → Notification preferences**. It is off by default. Both events support email and authorized direct messages. Group webhooks do not receive them.

## Finding content and resuming reading

Search for a title, text, alias or file. All terms must match. Use double quotes for a phrase. **Advanced filters** can combine spaces, pages and subpages, creators, tags, types and dates. You can limit matches to titles or file names. Dates use your browser’s local time zone. Older files without a reliable uploader or upload date cannot match a filter on that field.

- Open a text result and use **Previous match** and **Next match**. **Back to results** keeps your query, filters and position. Title and alias matches are identified separately.
- Click an attachment name or matching excerpt, or press `Enter` on the result, to jump to the attachment on its parent page. Click **Preview** or press `→` to view and download the file from the results list. The highlighted excerpt in the preview also opens the parent page.
- Open **Recently viewed** in the space overview to resume reading across spaces, remove individual entries, clear all spaces or turn off history. Each account keeps up to 50 entries for 30 days in this browser, scoped to the deployment path. Entries contain no page titles or text. Access is checked before display.
- Use the block menu or **More → Copy link to block** to send a link to a paragraph. Recipients still need access. A message appears when the original block can no longer be identified after edits or deletion.
- **More → Find on page** supports case-sensitive search. When editing a document or review draft, replace one match or preview and replace all. Undo a batch in one step. Rich text skips matches that span incompatible formatting. In source mode, replacements affect the current buffer. The browser’s Find shortcut remains available.

### Find answers in published sources

Once a workspace administrator [configures answers](deployment.en.md#answer-and-embedding-services), signed-in members can select **Ask the knowledge base** in the sidebar or **Ask** in document search. For a trusted service, the default scope includes accessible spaces with AI enabled and quota remaining. Use regular search for title and text matches.

AI is off by default in every space. After a successful model test, space managers can review the model and what data it receives under **Settings → Space → AI answers**. Choose **Allow AI in this space**. Services requiring confirmation also need [workspace approval](#allow-questions-to-an-external-model). Trusted services can receive content without prompting members. This may include content members can read but cannot export. Files still require download permission. Enabling AI does not upload the whole space. Questions send the question, included prior questions, matching excerpts, titles or file names and review status. Only extracted text from attachments is sent. Disabling answers excludes the space from future questions. Approved indexing continues. Previously sent content cannot be recalled. Workspace administrators can [set daily limits](deployment.en.md#daily-ai-limits).

1. Press Ctrl+K or open search and select **Ask**. Pick a space and optionally a folder. A single space and folder carry over from search. If the search covered multiple spaces or folders, choose a scope before submitting. For a trusted answer service, choosing all spaces searches the spaces you can access.
2. The question field stays at the top while you scroll through the answer. Enter a question such as “What should I check before rolling back?” or choose **Find steps**, **Compare options** or **Summarize** and fill in a topic. If prompted, check the destination and select **Allow sharing with this service** once per visit. Press Enter or choose **Submit question**. The model runs only after submission. Use **Synthesize** to combine sources. Open the numbered citations to verify each point. Choose **Excerpts** to see selected passages directly. History is off by default.
3. [Check the excerpts and their sources](images/local-answers.png). Move between results with the arrow keys and press Enter to open one. Each document citation identifies the space, page and revision and opens the matching paragraph when available. File citations include the file name and available location. Opening or enlarging a preview checks the original citing page again. If that citation is stale, submit again even if you can still open the file elsewhere.
4. Choose **Ask a follow-up** to keep the last answer visible while you type. Expand the list to check which earlier questions will be included (up to three). Each request retrieves evidence again using current permissions. Prior model output and passages are discarded. Choose **New question** or change the scope to clear the context.
5. Verified material takes priority. Expired sources are excluded by default. To check an older rule, select **Include expired sources** and resubmit. Look for the expiry warning.

Knovia matches keywords in titles, aliases, text and indexed attachments. Where available, it automatically adds passages with similar meaning, deduplicating up to 12 passages per question. If the index is unavailable, out of quota or too slow, answers continue with keyword matches. Ordinary search makes no model requests.

For matches in tables, answers include the column headings and matching row when they fit. Short tables appear in full so you can check each label against its description.

The embedding and answer services have separate trust settings. Even with an existing index, finding related passages requires sending the current question and included previous questions to the embedding service. Trusted services receive them automatically. Services requiring confirmation are used for a single selected space. You can skip that step and keep asking. The approved answer service can still receive questions and matching excerpts.

If [sources disagree](images/local-answers-conflict.png), open each one and check its scope and dates. If the sources cannot confirm an answer or the model is unavailable, check the related sources or search the documents. If you came from search, **Back to search** restores the original query and filters. If you came from the sidebar, **Back** returns to your previous page. Returning to the tab or changing the question or scope clears old results. If a source or permission changes while you wait, submit again.

### Manage document embeddings

1. Ask a workspace administrator to [configure the embedding service](deployment.en.md#answer-and-embedding-services). Open **Settings → Space → AI answers → Document embeddings**. Check the recipient and daily quota. Indexing is off by default in each space, even when answers are enabled. Select **Allow document embeddings in this space** and confirm the scope to enable indexing.
2. Checking or clearing a parent page also changes all its descendants, including pages hidden by the filter. A dash indicates a partial selection. The label tells you whether the parent itself is selected. **Only this page** selects the parent and clears its descendants. Only selected published pages and their published updates enter the queue. Select new or moved pages again. Excluded pages remain eligible for existing keyword answers.
3. Optionally include extracted attachment text. Select both the owner and a page directly referencing the file. Confirming the scope saves your choice even if no attachments qualify. Preview and approve new or newly extracted attachments separately. Original files stay on the server.
4. Preview the recipient and the page, attachment and character counts. Confirm the scope and quota impact even for a trusted service. If trust is unchecked, also approve transmission. The selected text and updates are then sent automatically and can consume substantial quota. Sent data cannot be recalled.
5. Track indexed, pending, failed and skipped items. Pages without usable text are skipped. Pending indexing resumes after the daily reset at 00:00 UTC. Retry failed items after resolving provider issues. Pausing leaves current entries available. Turning the space switch off stops new indexing requests and semantic retrieval. Confirm the scope again to reuse unchanged entries. To remove stored vectors, switch indexing off and confirm **Clear index**. Original documents are retained.

### Allow questions to an external model

If a workspace administrator leaves trust unchecked when [configuring answers](deployment.en.md#answer-and-embedding-services), open **Ask** from document search and select a space. Check the provider and address. A workspace administrator chooses **Allow workspace sharing** in AI settings or in the question view, then a space manager chooses **Allow sharing from this space**. The [administrator view](images/external-manage.png) lets each administrator stop sharing at their level. Stopping workspace sharing also revokes approvals in every space.

If the manager who approved sharing steps down, the space loses that approval. It needs a fresh approval even if the same person returns.

For example, to check rollback steps, select the operations manual space and the relevant folder. Type the question and [review the destination and scope](images/external-confirm.png). Select **Allow sharing with this service** and submit. This covers new questions, follow-ups, changes in search scope and visits to personal history within the open answer page. Knovia checks permissions on every request. Consent ends when you uncheck the box, leave the page or reload. A change of recipient or a revoked approval also requires fresh confirmation. The illustrations show a local test service.

The provider receives your question, the listed previous questions and eligible excerpts with titles or file names, verification status and expiry flags. Published sources require both read and export access. Files also require download access. Personal history controls storage in Knovia only. Check the provider’s retention policy. Revoking access cannot recall data already transmitted.

Even with personal history off, a space manager can see your account ID and the time of a call reservation for a service requiring confirmation in [Space audit](deployment.en.md#checking-audit-events). The event excludes questions, answers and citations. A reservation alone cannot confirm receipt by the provider.

Knovia discards an answer if permissions or source versions change while you wait. Reopening history also checks authorization. When the daily allowance runs out or the provider is unavailable, review related sources or return to search.

### Manage personal answer history

To revisit rollback instructions on your next shift, open [My history](images/local-history.png) in the question dialog. Review what will be saved, choose **Enable history**, then **Back to question**. Earlier questions stay out of history. Only you can open your entries through the app, even if other members manage the workspace.

Knovia keeps the latest 50 entries and lists 10 at a time by date, time and number. Open an entry to see [the question, excerpts and citations](images/local-history-open.png). Follow-up entries include the submitted previous questions. History omits generated text. Reopening shows rechecked excerpts without calling the model. Knovia checks the original sources, including related documents and files. If the material has changed, expired, been archived or become inaccessible, the previous answer may be hidden. Ask again using your current scope.

- **Stop saving** keeps existing entries. A question still awaiting a response when you stop will stay out of history.
- **Delete entry** removes a single record, even when its original sources are unavailable.
- **Clear history** asks for confirmation and includes all pages of entries. If saving remains enabled, later questions will be saved.

### Searching inside attachments

Press `Ctrl+K` or `⌘K` and enter a phrase from the manual, such as “failover procedure”. In **Advanced filters**, select **Attachments** and leave the full text in scope. A result for `runbook.pdf` shows the matching passage and its page number even if the phrase is missing from the file name. If the preview cannot jump to that page, search for the phrase in the original file. See the [search result](images/file-results.png) and [mobile preview](images/file-preview-mobile.png) in Chinese.

| File | Location shown |
| --- | --- |
| PDF with a text layer | Page number. Font mappings and layout can affect extraction. Knovia does not run OCR on scanned images |
| DOCX | Paragraph and recognized headings. Lists and table text are searchable. Page numbers vary with layout |
| Readable text, including JSON, logs, source code and Markdown | The original line number includes blank lines. Expand the preview to highlight the matching line. |

Content detection works even without a filename extension. It recognizes UTF-8, UTF-16 with a byte order mark, some unmarked UTF-16 and recognizable GB18030 text. HTML and scripts display as plain text. The ordinary preview shows the first 256 KiB. Search results and AI citations can take you to a later matching line.

Indexing begins after a published page links directly to the file. Allow time for processing. References only in drafts, history, trash or archives do not qualify. You need read and download access to both the file’s owner page and at least one active referring page.

If the search only finds file names, check whether you limited it to names. Scans, encrypted files, damaged or unsupported formats and files over the limit remain searchable by name and alias.

Space administrators can open **Settings → Space → Full-text search** to check progress and retry temporary failures in the selected space. Expand **Space exclusions**, enter one filename or pattern per line and select **Save space rules**. Matching attachment text is excluded from full-text search and AI answers. Workspace rules always apply. Select a filename to open its owning page. Each indexed file shows the number of bytes used by its extracted text and location data. Workspace administrators can [manage indexing and exclusions](deployment.en.md#attachment-text-search).

### Organizing space shortcuts and tags

Space administrators can select **Manage shortcuts** in the overview to add pages from the space or HTTP and HTTPS URLs without credentials. Drag entries or use the arrows to reorder up to 50 items. Members see the first six available entries by default. External links show the domain. Administrators can see which internal shortcuts need repair.

Select **Manage tags** to see usage. Enter a new name to rename a tag or select an existing tag to merge. **Remove tag from pages** keeps the pages. Review affected pages and duplicates before confirming. If associations change, preview again. Affected pages already in Trash receive the update on restore.

### Naming official versions

Under **Version history**, members who can view history and edit properties can name a snapshot, add a description or select **Save and name the current official version**. Names must be unique on the page. A version link survives renaming and requires permission to view history.

**Naming a snapshot does not extend retention.** A space administrator can select **Keep indefinitely**. Other references may still protect a snapshot after the administrator releases it. Permanently deleting a page removes its history too.

### Verifying published content

Under Page details → Content verification → Set up verification, space managers can assign a member with read and edit access. Choose no schedule, 30, 90, 180 or 365 days, or a specific date. Verification is off by default. A specific date expires at midnight at the start of that day in the server’s local time zone. Ask the space manager to pick a new date once it has passed.

After checking the published page, the owner chooses Verify current content. If the published version or the verification settings change during confirmation, check them again. Changes to the published title or body require verification again. Work in a review draft leaves the published status intact. Readers with access to the relevant history can compare the last verified version. If the owner loses eligibility, a space manager can reassign the page.

Verification checks the title, rendered content, searchable text and collaboration data. Re-encoding or clearing collaboration data can require a fresh check even if the page looks unchanged. The history comparison may not show differences limited to searchable text or collaboration data.

### Reporting and handling page feedback

Select **Page feedback** at the bottom of a published page or **Report this paragraph** in a paragraph menu. Signed-in readers can mark the page **Helpful**, **Outdated**, **Incorrect** or **Unclear**. The last three choices allow a note of up to 500 characters. Repeating the same report on the same version and location creates one entry. Helpful votes create no work. Reporting an issue does not grant permission to comment or edit.

Owners can open a report from their inbox or choose **Page feedback** in the space menu. If no owner qualifies, space managers handle reports under **Maintenance center → Page feedback**. Choose **Start work** or go straight to a decision. You can include a note and link the current published version. Publish any changes to the document before linking the fix. A report keeps its original version number. Opening an older version requires access to history and a retained copy.

For example, a reader reports an incorrect closing time on version 1. The owner updates the document and links version 2 when marking the issue fixed. The reader can open the outcome from the inbox and see the explanation and the linked version.

Notifications follow current permissions. Choose email or direct messages for **Page feedback and outcomes** under **Settings → Account → Notification preferences → Tasks and verification**. Email is off by default. Existing personal forwarding and group webhook subscriptions do not include this event.

### Maintenance center

Space managers can open Maintenance center from the space overview. It starts with pages awaiting handover, past their deadline or containing links to review. Other filters cover pending verification, upcoming deadlines, 180 days without an update, empty content and pages without an owner. Narrow the list by branch, owner name, tag or update date. All maintenance reasons groups multiple findings on one row per page.

Each batch checks up to 50 candidates. Select Check more pages to continue. The count covers distinct matches found so far. Open a page by its title and manage verification under Page details. Checks never archive or delete content automatically.

### Archiving and restoring pages

Space managers can archive a finished project while keeping internal links available for reference. Archived pages retain their content, hierarchy, history, permissions and files. They still count toward storage and have no automatic removal date.

1. Open **More → Archive page** in the tree or use the page menu.
2. Select **This page only** or **Entire branch**. Review the pages, unfinished tasks and affected shares. Publish or discard any review drafts first. Ask active editors to save their work.
3. Confirm any task pauses and changes to sharing, then select **Confirm archive**. Changing the scope clears your confirmation. Preview again if the content, permissions or shares have changed.
4. To restore, follow the original link or select **Archived** in **Maintenance center** and open the page. Select **Restore from archive**, check the scope and choose **Confirm restore**. Restoring a branch applies only to pages in that branch archived in the same operation. Earlier archives remain separate.

For example, an operations handbook has two chapters, Deployment and Rollback. Deployment has a child page called Checks. If you archive Deployment alone, members with access can still work on Checks. Its parent appears as **Archived parent** only to members allowed to see it. Archived pages stay out of default search. The original internal link allows reading and file downloads subject to current permissions.

If the handbook shared all three chapters, archiving Deployment removes both Deployment and Checks from that link. Rollback remains available. A link starting at Deployment itself is revoked. This applies to both live and fixed shares. **Restoring a page does not reopen its former public links.** Set up sharing again and obtain the necessary approvals.

Restored pages keep their position and use current permissions. Older editing sessions cannot overwrite them. Use the account panel to export local drafts. Copy unsaved Markdown separately before reloading. See [delivery and privacy](notifications.en.md#delivery-and-privacy) for paused notifications. Recovering an archived page from Trash keeps it archived. Before confirming permanent removal, check the affected archive, history, retained version and share counts.

If the parent was permanently removed, restore the page from Trash and explicitly select a new parent or the space root. Review each member’s effective permissions and their source before confirming. Preview again if the destination or its permissions change. Archived pages remain read-only at their new location.

An older personal share that automatically includes the author’s other pages will skip the restored page even if the author later moves it into the shared tree. Review the scope and obtain approval again, creating a new link if needed. Independent shares and unrelated chapters remain available.

### Checking broken links

Space managers can filter the **Maintenance center** by **Links to review**. On mobile, open **Space actions** first. Background checks read published content. Saving or publishing queues the changed page and affected references. After an upgrade, existing documents are checked in batches. Results can take a moment to appear. Changes in drafts take effect after publication.

1. In the [maintenance list](images/maintenance-links.png), choose **View link issues** for a page. For example, a paragraph linked from a release guide may have been removed. Open the source title to locate the original sentence in a new tab. If there is no paragraph anchor, the source page opens.
2. Verify the destination and correct the link using the normal editing or review workflow. After saving or publishing, return to the report and select **Recheck batch**. Consider restoring a target from the trash. An unavailable target may be in another space or have restricted access. Check it manually. Archived targets remain readable. They are listed separately in the report and do not, on their own, put the source on the repair list.
3. Select **Check broken links → Recheck space in background** to run a full check. You can close the window and come back later to see the [completion time](images/maintenance-recheck.png). If the checker cannot read a document, it keeps any findings from the same version and continues checking other pages. It retries automatically. You can also start another check after the file becomes available. The report covers up to 16 source pages and 64 references per batch. Even when one batch shows no issues, more pages may remain.

The checker streams references and anchor identifiers from HTML larger than 2 MiB. External URLs receive a local format check. Configure the canonical site URL for background checks of absolute internal links. Manual checks also recognize the current site address. The checker sends no requests to those sites, edits no content and sends no reader notifications.

### Selecting multiple pages

Suppose a colleague is taking over the on-call manuals. Open **Maintenance center**, filter by the previous owner and the “On call” tag, and run the search.

- **Select this page** selects the pages currently listed. Tag changes and ownership transfers leave unselected children alone.
- **Select all matches** scans the remaining pages. Even if none of the first 50 candidates match, there may be matches later. Pages created after selection are excluded.
- You can also choose **More → Bulk actions** beside a page in the tree. Members can add and remove tags on pages they can read and whose properties they can change. Transfers, archiving and restoration require a space manager.

A standard batch covers up to 100 affected pages. Previews expire after five minutes. For example, 101 separate manuals take two batches. Check the scope of each before confirming. If someone changes a document or its permissions during the second preview, review that batch again. An earlier confirmed batch stays in effect. To reverse it, preview and confirm the opposite action separately.

### Archiving or restoring several pages

Choose **Archive pages** in the [filtered list](images/batch-pages.png). Select **Selected pages only** or **Entire branch**, then **Preview archive**. Selecting a parent and a child counts the child once. In this example, one of the three selected pages has an unselected child, so the [branch preview](images/batch-confirm.png) covers four pages. Check drafts, tasks and affected public shares. Preview and confirm an indivisible branch over the batch limit separately.

To restore documents, filter the maintenance list by **Archived**, select the documents and choose **Restore pages**. Restoring a branch only includes pages archived together. For example, a weekly report archived on its own before the rest of the project stays in the archive. Revoked shares stay revoked.

### Moving several pages within a space

Select pages under **More → Bulk actions** in the tree or in **Maintenance center**. Choose **Bulk move**, set **Parent page** to a destination page or **Space root**, and choose **Preview move**. You need permission to move the affected pages and create pages at the destination. To reuse material in another space, copy it there. The originals stay in place.

For example, select Project overview, Deployment manual and Related materials and move them under Project archive. Deployment manual already belongs to Project overview, so it stays under that page. Two more children move with the branch, bringing the [preview to five pages](images/batch-move.png). Pages marked **No change** stay in place.

Check who will have access, which shared links will change and how many tasks are still open. Choose **Confirm move** to apply the changes. If the preview flags review drafts, resolve them first and preview again. A branch of more than 100 pages that must move together requires a separate preview and confirmation.

### Adding or removing a tag on several pages

Select the pages, including any without an owner, and choose **Bulk tagging**. Enter one tag and select **Preview addition** or **Preview removal**. For example, when adding `dev-ops`, pages already tagged `Dev Ops` show **No change**. Confirm within five minutes. A change to a page or its permissions can cancel the entire batch. Unselected children retain their tags. Audit events for changed pages share a batch ID. Tag edits generate no content update alerts.

### Transferring ownership

When a maintainer leaves, filter **All pages with verification enabled** by owner and branch. Select their manuals and choose **Transfer ownership**. The new owner must already be able to read and edit every selected page and must not own any of them. Assign a first owner under Page details.

Each batch transfers up to 100 pages. Selecting a parent leaves its children unchanged. Choose **Preview transfer**, check the current owners, status, due dates and unresolved feedback counts, then handle any review drafts separately. Personal tasks keep their assignees without sending new notifications. To reassign an item, open [Task settings](#assign-tasks-on-a-page) on the page. The preview expires in five minutes. A change to a page, path or access rule can cancel the entire batch and require a fresh preview. Authorship, sharing consent, access rights, past confirmations and due dates stay in place.

### Watching pages, branches and spaces

Choose **Watch page** in the page menu. Select **This page only**, **This page and subpages** or **Entire space**. Watching a project branch includes new chapters and published changes. Overlapping watches count each update once. Check inherited sources in the dialog if you still receive updates after removing a direct watch.

**Mute this page** preserves watches and leaves subpages alone. Digests follow Beijing calendar days and group imported pages. Pages you can no longer read are excluded. Comparing versions requires history access. Choose email or direct messages under **Notification preferences → Collaboration**.

### Starting with a built-in template

| Goal | Steps |
| --- | --- |
| Record an incident | Choose **Create from template** on the space overview or in the parent page menu. Select **Incident review** and enter the system name. |
| Add a project to an existing space | Choose **Software project** and enter a name. The full tree has 21 pages. Excluding **04 Testing** leaves 18. |
| Start a separate team space | On Home, choose **New space**. Set its name, permissions and sharing options, then select **Choose a space template** and **Operations team**. |

Check titles, sections, tags and public access in the preview. Existing public links that include subpages may expose the new pages. The preview fixes the date in Beijing time for 30 minutes. Preview again if the destination or access rules change. Each project links to its own pages, which you can edit independently. The six page, two folder and two space templates currently include no files.

### Managing a space’s page templates

Space administrators can open **Settings → Template management**, choose a space and start a draft in **Manage page templates**. Choose **Use rich text** for tables, headings and task lists. On an unrestricted page you can copy, choose **Save as page template** from the page menu. Knovia uses the published content and leaves out review drafts, comments and history. Remove customer details, credentials and personal information before publishing.

For example, add a required variable named `System`. Use `{{date}} · {{System}} shift log` as the title and `Recorded by {{user}}` in the body. You can set a default and length limit. When creating a page, the author enters the system name and Knovia supplies the date and current user. Each space supports up to 100 custom page templates. Each template can use 12 variables and up to 16,000 body characters, including formatting markup.

Save and preview the draft before publishing. Members continue to use the published revision while you edit. Disabling a template stops new uses. Changes require a fresh preview and leave existing pages intact.

### Design a folder template for an existing space

A team that manages several systems can create a release folder for each system in the same space. The new folder inherits access from its destination.

To start from existing pages, open the root page and choose **Save as folder template**. You need permission to copy the whole branch. Choose **Edit rich text** to revise individual pages. Links must resolve within the selected pages. Unchecking a branch updates the file count and size. If you see a [warning about a link to an excluded branch](images/template-rich-dependency.png), include that branch again or remove the reference in the template. To start with a blank folder, follow the steps below.

1. A space administrator opens **Settings → Template management**, selects a space and chooses **Manage folder templates → New folder template**. Name it “Launch checklist”, set the root title to `{{System}} release` and add a required variable named “System”.
2. Use **Add child page** for “Preparation”, “Optional checks” and “Review”. Add “Rehearsal” under “Optional checks”. Mark “Optional checks” as an **Optional branch**. Drag siblings to reorder them or use **Move up** and **Move down**.
3. Enter content or tags on each page. To reuse a published page template from this space, choose **Link a page template**. Publishing pins the selected version. If the page template changes while you edit, choose **Refresh page template versions** to keep your work. Select the version you want and check that shared variable definitions agree before you save and publish.
4. Choose **Save template draft**, review the pages and select **Publish folder template**. Members need permission to create pages at the destination. Applying tags also requires permission to change titles and tags. If only optional branches have tags, members without that permission can uncheck those branches and preview again.
5. [Try the branch selector](images/template-branch.png). Enter “Orders” and uncheck “Optional checks”. The preview shrinks from five pages to three. Confirm to create “Orders release” with “Preparation” and “Review”. Check the public access warning if a parent automatically shares new pages. If the root name is taken, enter a different folder name and preview again.

### Prepare a space template for a new team

For a new operations group, choose **New space → Choose a space template → Operations team**. [Preview the built-in operations space](images/template-ops.png). It creates three top-level pages for shifts, releases and emergencies with one child each, six pages in total. The space gets independent copies of “Incident review”, “Inspection log” and the “System launch” folder template. Existing spaces are unchanged.

- **Author a template.** A workspace administrator opens **Settings → Template management → Manage space templates → New space template**. Set up pages and tags. Choose **Add top-level page** for more sections. Add starter page and folder templates as needed. Save a draft, check the content is safe for everyone who can create spaces, then choose **Publish space template**. Publishing alone creates no space.
- **Create a space.** Members with permission to create spaces review the name, visibility, default role and external sharing policy. Use the [custom space preview](images/template-space.png) to check the pages, tags and templates to copy. The form sets the access rules. Defaults are private, read-only and external sharing off. The creator becomes the first space administrator. Memberships, grants and reminders are never copied from other spaces.
- **Update or disable.** Only the corresponding administrators can view drafts. Changes leave existing documents and copies in other spaces intact. Publishing a new version or disabling a template invalidates outstanding previews. Audit records cover publication, disabling and creation. Drafts and previews send no notifications. Created pages follow normal watch rules.

The limit of 100 items includes starter page templates and nodes inside starter folders. Nodes can nest up to ten levels below the root. Templates for new spaces cannot refer directly to private pages or files in another space.

### Copying a handover with attachments

1. Add a checklist table, a task and a manual to a published handover page. Choose **Save as page template**. In the [template editor](images/template-rich-editor.png), add `{{System}}` to the title and table. Define a variable with that name. Review the defaults, text and attachments before publishing. Remove unsupported embeds, live mentions and links outside the template.
2. Choose **Create from template** at the destination. If you manage both spaces, you can select the other space under **Template source space**. This creates documents without granting access to the source library. Enter “Orders”. Check the destination, permissions, public sharing scope, file count and size in the [mobile preview](images/template-rich-preview.png).
3. Confirm and open the [new handover](images/template-rich-result.png). Tasks start unchecked, with no inherited assignments or reminders. Create another handover for “Monitoring”. Each has independent files and tables. Editing one or publishing a template revision leaves the other intact.

You need permission to copy the source, download the referenced files, create pages and upload at the destination. If a file disappears from the source, permissions change or capacity runs out, creation stops. Check the source, permissions and quota before previewing again.

If Knovia detects that you have lost access while editing or filling out a template, it clears the source and preview. Copy any of your own text still shown in the dialog before closing it. Recovery is limited to plain text you added and kept. It may omit text restored by undo or redo. Formatting and deleted text are excluded.

### Submitting a template for workspace review

An operations team can offer a private release drill checklist as a starter for other teams. The space administrator submits an independent copy. Workspace administrators review only what was submitted. If you manage both spaces and want to create documents once in an existing space, use [direct copying](#copying-a-handover-with-attachments).

1. Open **Settings → Template management**, choose the source space and manage page or folder templates. Choose **Submit a copy** next to a published version. Give it a public **Copy name**, such as “Shared drill handbook”, and select [**Preview copy**](images/template-submission.png). Unpublished changes stay in the source space.
2. **Check every title, body and variable label.** The copy retains text, hierarchy, optional branches and variables in use. Rich text becomes plain text. Attachments, links, tags, default values, assignments and reminders are left behind. Names, project codes or internal instructions typed into the content may remain. If necessary, close the preview and publish a separate example with those details removed. Check the box and select **Confirm submission** only when the content is suitable for members who can create spaces.
3. A workspace administrator opens **Settings → Template management → Manage space templates → Review template copies**. [Check all pages](images/template-moderation.png) and choose **Approve** or **Decline copy**. Submitters can track the result in **My submissions** in the original library. Repeating a confirmation creates one entry. If reviewers act at the same time, the first successful decision stands.
4. To use an approved copy, create or edit a space template, choose **Add an approved copy**, select “Shared drill handbook” and select **Add as a starter template**. Save, preview and publish. Each new space created from that template receives a checklist it can edit independently.

The workspace stores the snapshot you confirmed. Editing or disabling the original does not withdraw it. If the original changes, your role changes or a source page becomes restricted before submission, check the version and permissions again.

Some titles depend on default values. For example, both variables in `{{Client}} {{Project}}` might be optional in the source. If removing their defaults could leave the title blank, the copy will require a value for one of them. Review the required fields in the preview. Defaults and required fields in the source stay unchanged.

## Editing and review

A new blank page opens with the cursor in the title field. You can start with the body and add a title later. If you leave the title blank or clear it, the body still saves automatically. The page tree, breadcrumbs and search results show “Untitled page” until you enter a title. Renaming keeps the same page link. Even a completely empty page stays in your space.

In edit mode, type `/` on a blank line to open the insert menu. Select text to comment on it. Mention a member in the document to trigger an in-app notification.

When review is enabled, collaborators edit a draft. Readers and external visitors see the published version until the next publication. A returned or withdrawn draft can be edited again.

- **This review only** is the default. Publishing or discarding the draft turns review off and clears temporary draft members.
- **Ongoing review** keeps review in effect after publication. A manager can turn it off manually.

### Plan your day on the dashboard

Open **My dashboard** from the sidebar. On a phone, open **Navigation** first. Start with all spaces or select a single project.

| Tab | What you can do |
| --- | --- |
| To do | Open a review, revision, assignment, feedback item, verification, invitation or request awaiting your approval. Choose **Load more** after the first 40 items |
| Started by me | Track drafts, requests and reviews where you have voted and others still need to respond |
| Unread | Read up to 100 recent unread notifications. Marking them as read leaves unfinished work in **To do** |
| Recently viewed | Continue reading published pages visited by this account in this browser, or remove individual entries |

Select an assignment to jump to the matching checkbox. Use your browser’s Back button to return to the filtered list. If a colleague completed the work elsewhere, select **Refresh**. Losing access to a space removes its titles, filter and counts.

While a space is frozen, you can still read assignments in **My tasks**. Eligible items return to **To do** once the space has an active manager again.

### Assign tasks on a page

An editor preparing a product manual can ask a reader to check table layout on a phone. The reader reports completion, and the editor verifies the result before checking the box.

1. In edit mode, type `/` on an empty line and insert a task list. Place the cursor in the item and open **Task settings**. You can leave ordinary checkboxes unassigned.
2. Choose a member who can read the page. Check the account number next to the name if two people share a name. The list shows who can check the item and who can report completion. Add a due date and reminders as needed. Saving the published page sends the assignment to the recipient. Draft assignments, reassignments and checkbox changes take effect on publication.
3. Open **My tasks** in the sidebar. On a phone, open **Navigation** first. The list spans accessible pages, with undated items last. Select an item to highlight its original paragraph, even if several tasks have the same text. Marking a notification as read leaves the task open.
4. Editors check the box in the document. A reader can choose **Report completion**. The task shows **Awaiting editor confirmation** until an editor verifies the report and checks the box. On pages with continuous review, check the box in a draft and publish it.

A reader invited to edit a draft can change paragraphs and check unassigned tasks. Only page editors can check or remove assigned tasks. If someone assigns an item while you are changing it, a conflict message may appear. Once the browser confirms it has kept a local copy, choose **Open latest draft** to continue editing. Use **Export local drafts** in the account panel to recover your unsaved text. If the browser cannot save a copy, keep the page open while you preserve your edits.

When reminders are enabled, they use server calendar days. The assignee receives a reminder one day before the due date and another on the first overdue day. Rescheduling replaces those dates. Archiving pauses reminders. Restoration uses current permissions and dates. See [email options](notifications.en.md).

Page copies start without assignments. Public links omit the assignee and due date. Check the affected tasks before applying source changes or restoring a revision. Losing read access removes that page’s items from **My tasks**.

## External sharing

The link duration defaults to seven days in the sharing panel. You can also choose one day, 30 days, a specific local date and time or no expiry. Each day is 24 hours. Check the time zone offset before confirming. If the space allows fewer than seven days, the default is one day. Use a custom date and time for other durations within the limit.

Each creator can have one link per root page. Filter links by active, awaiting consent, expiring within 24 hours, expired or paused. For a live link with pending or granted approvals, save the root page alone before extending the deadline, making the link permanent or removing its password. Then invite the authors again. See below for fixed versions.

At the deadline, the server denies new guest requests for pages and files, including copied attachment URLs. Visitors keep any content already received. Replacing an expired live link starts with only the root page. The old address and all chapter approvals expire with the previous link. For an expired fixed version, revoke the link and prepare a new manifest. See [Notifications](notifications.en.md) for reminders.

Guests can read without a member account. Check the text, images, attachments and selected chapters first. By default the link exposes only the current published page. Readers see each new published version.

### Check what visitors will see

For a live share, choose the scope and review the chapter and attachment counts. For a fixed share, prepare the manifest and collect approvals first. Open [**Visitor preview**](images/share-preview.png) and switch between chapters to check the titles and text. Verify that the intended chapters appear and internal notes stay private. Preview again after a change in content, selection or permissions.

Only the sharer can use this preview. Images display as placeholders. Links and attachments cannot open from the preview. Previewing creates no public link, sends no invitations and grants no guest access.

### Set link duration and password requirements for a space

1. As a space manager, open **Settings → Space settings**, select a space and find **External sharing rules**. Enter 0 for no limit or a whole number from 1 to 3,650 for the maximum number of days from the time a link is saved. You can also require passwords. Check that the site uses HTTPS first. Both creators and visitors need HTTPS to use passwords.
2. By default, the rules apply when a member creates or edits a link. To restrict existing links now, select **Also apply to active links and links awaiting approval** and click **Preview impact**. Check how many links will be shortened, revoked or left unchanged, and check the new deadline. The preview lasts five minutes. Preview again if permissions or the scope of a share change.
3. Revoking links without passwords requires an extra checkbox. Click **Confirm changes** to apply the rules. Revocation disables the original and chapter links. A shorter deadline requires verified visitors to enter the password again. Relaxing a rule later leaves revoked links inactive and deadlines unchanged.

For example, consider two permanent links without passwords and two protected links with 30 days and one day left. [Set a seven-day limit and require passwords](images/space-policy-settings.png), including for existing links. The [confirmation dialog](images/share-policy-check.png) shows one shortened link, two revoked links and one unchanged link. The link with one day left keeps its original deadline. Both screenshots use the Chinese interface.

When editing an existing link, choose a compliant deadline if the old one exceeds the limit. You cannot remove a required password. If an older client omits the deadline, the server treats new links as permanent and preserves the previous deadline on edits. It rejects changes that break the rules. Creators can still revoke their links.

### Protect a link with a password

1. On an HTTPS site, open **Share** and select **Set password** under **Access password**. Enter 10–72 bytes, then save. Some characters occupy several bytes. Send visitors the link and password separately.
2. Visitors initially see only a password prompt. Once verified, that browser can use this link for up to eight hours or until its deadline, whichever comes first. Other links and other browsers require separate verification. A member login or a copied attachment address cannot bypass the prompt.
3. Reset a forgotten password. Changing the password, shortening the deadline, removing a chapter from the share or restarting the server requires verification again. Replacement links keep password protection by default. Removing the password requires confirmation and allows anyone holding the active link to read.

If moving a branch removes chapters from view or a permission change removes access to a shared attachment, visitors must enter the password again. Moving the branch back or restoring permissions will not reactivate the old session. While Knovia is still indexing attachment references, a change in download rights may also prompt another check.

### Share a fixed version

A help center can follow the latest published version. A signed acceptance manual may need to keep its original contents. A fixed version preserves titles, chapter order, text and the files referenced by each chapter. Subsequent edits, new chapters and replacement files with the same names stay out of that delivery.

1. On the root page, open **Share → Fixed version share**. If you already have an independent link for this page, revoke it before switching modes. The old address will stop working.
2. [Choose chapters and versions](images/fixed-pick.png). Each page defaults to its current published version. With history access you can also select an older named version. Set the duration and password, then click **Prepare manifest**. This invites the authors and starts the expiry clock. Guests cannot access the content yet.
3. [Review the manifest](images/fixed-manifest.png). Check the authors, versions, files, retained size and approvals. Each other author must approve the specific version, even when a space administrator initiated the share. You can remove a branch that lacks approval or a required file. Resolve any problems with the root before publishing.
4. Refresh the manifest to check progress. If published content changed, choose **Use latest versions and invite affected authors again**. Unchanged chapters keep their approvals. If the space rules now prevent publication, revoke the share and prepare a new manifest with the required duration and password.
5. Click **Confirm publication** and copy the link. The [guest view](images/fixed-guest.png) shows the signed version with its original deployment checklist. The screenshots use the Chinese interface.

For a file from another page, include that page and choose a version that references the file. After publication, you can shorten the duration or change the password. If another author’s consent is involved, extending the deadline or removing the password requires revocation, a new manifest and fresh approval. To deliver different content, revoke the share and make a new selection.

When an author withdraws approval, loses required access or moves a chapter to another parent, the affected branch and files become unavailable. Loss of the root disables the entire link. A pending manifest also retains its versions and files. Revoke any unused manifest without an expiry date. Other active shares and manual retention still protect a version after expiry, revocation or removal of the branch.

### Select what to share

The following rules apply to live shares that follow the latest published content.

| Sharer | Available scope |
| --- | --- |
| Member with sharing permission | This page and subpages they created. Other authors must approve each of their chapters by invitation. |
| Administrator of this space | Published pages and selected chapters in their scope. Selecting a nested page includes its ancestors along the path. |

Space administrators can enable **Automatically include new subpages**. Pages created or copied into a shared branch will join the link. Existing pages moved into it still require manual selection. Turning this off preserves pages already included.

- Select **Shared externally** in the page header to check which links expose it. Restricted source names stay hidden. Only the link creator can copy their own link.
- Under **Received share invitations**, approve, decline or withdraw permission. Authors can withdraw even after losing read access or moving the page out of the original folder. Visitors need an approved path through every chapter to reach a page.
- Turning off **Include subpages** clears that link’s selections, invitations and permissions. Other links may still expose a page after a link is revoked. Check the space overview.
- When the sharer loses permission to share the source page, the link is revoked. Regaining permission requires a new link. Other active links evaluate each chapter against current permissions.

## Import, export and backups

Markdown and Notion exports can bring in page trees, resolvable links and local attachments. Notion accounts, permissions, comments and history stay in Notion. Use the [dedicated converter](docmost-migration.en.md) for Docmost.

When a member exports a page, a combined document or a whole space, bundled files require a visible reference and permission to download. Files still waiting to be inserted into a document are excluded from ordinary member exports. Copying a page with attachments also requires download permission at the source and upload permission at the destination. If access or content changes during the operation, check the selection again before retrying.

Export Markdown as separate pages or combine subpages in tree order. Preserve the directory structure when extracting bundled attachments. Use a [workspace backup](deployment.en.md#backup-and-restore) to migrate accounts, permissions, comments and history too.

## Trash

- Ordinary members can move their own pages to trash while they have creation permission. Both conditions must hold for every page in a branch. Space administrators can trash any branch without approval from the authors of its subpages.
- On a page they created, a space administrator can also choose **More → Delete permanently now**. This permanently removes the entire live branch, including pages by other authors. Previously trashed subpages retain their original deadlines and restore at the top level. Recheck permissions after restoring a branch that lost a restricted parent.
- Only space administrators can browse page trash, preview content and history in read-only mode, restore pages, permanently delete them or empty the trash. Restoring a parent leaves separately trashed descendants in place.
- Members and space managers can request deletion. A space manager who is also a workspace administrator can confirm deletion directly in **Space settings**. Workspace administrators can also delete any space in **Settings → Workspace → Spaces**.
- When you request, approve or directly confirm deletion, you see the current policy from **Settings → Workspace → Spaces → Space deletion policy**. By default the space stays in trash for 30 days. Immediate permanent deletion requires the space name and your current password. If the policy changes while you are confirming, refresh and confirm again.
- After deletion you stay in Settings. If the original space is gone, **Back to Knovia** opens the most recently visited space you can still access. If none remain, Home lets you find or create a space. Deleting a different space keeps your original document available when you return.
- Only workspace administrators can inspect space trash metadata, restore spaces, permanently delete them or empty space trash. This view has no content preview. Both trash levels retain items for 30 days. Restoring content leaves revoked links inactive.
