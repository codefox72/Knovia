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

Use **Space settings → Members and storage** to search for a member and check their role, usage and quota source. Select **Manage** in their row to invite them to co-manage, cancel that invitation, remove the member or block them from rejoining. Handle new members under **Requests and invitations**.

Select **Set default** above the table to change the default member quota or **Set quota** in a member’s row to set an override. **Inherit from space** clears the override. **Unlimited in this space** lifts just the local limit. Review the affected quotas and projected overages before saving. Reducing a quota preserves existing data and prevents further growth while over quota.

**Profile** shows both your overall personal quota and your current space allowance. Creating another space leaves your overall personal quota unchanged.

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

## Editing and review

In edit mode, type `/` on a blank line to open the insert menu. Select text to comment on it. Mention a member in the document to trigger an in-app notification. Search supports short Chinese terms, titles, document text and search aliases.

When review is enabled, collaborators edit a draft. Readers and external visitors see the published version until the next publication. A returned or withdrawn draft can be edited again.

- **This review only** is the default. Publishing or discarding the draft turns review off and clears temporary draft members.
- **Ongoing review** keeps review in effect after publication. A manager can turn it off manually.

## External sharing

Anyone with a share link can read without signing in. Check the text, images, attachments and selected chapters first. By default the link exposes only the current published page. Readers see each new published version.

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

Export Markdown as separate pages or combine subpages in tree order. Preserve the directory structure when extracting bundled attachments. Use a [workspace backup](deployment.en.md#backup-and-restore) to migrate accounts, permissions, comments and history too.

## Trash

- Ordinary members can move their own pages to trash while they have creation permission. Both conditions must hold for every page in a branch. Space administrators can trash any branch without approval from the authors of its subpages.
- On a page they created, a space administrator can also choose **More → Delete permanently now**. This permanently removes the entire live branch, including pages by other authors. Previously trashed subpages retain their original deadlines and restore at the top level. Recheck permissions after restoring a branch that lost a restricted parent.
- Only space administrators can browse page trash, preview content and history in read-only mode, restore pages, permanently delete them or empty the trash. Restoring a parent leaves separately trashed descendants in place.
- Members and space managers can request deletion. A space manager who is also a workspace administrator can confirm deletion directly in **Space settings**. Workspace administrators can also delete any space in **Settings → Workspace → Spaces**.
- When you request, approve or directly confirm deletion, you see the current policy from **Settings → Workspace → Spaces → Space deletion policy**. By default the space stays in trash for 30 days. Immediate permanent deletion requires the space name and your current password. If the policy changes while you are confirming, refresh and confirm again.
- After deletion you stay in Settings. If the original space is gone, **Back to Knovia** opens the most recently visited space you can still access. If none remain, Home lets you find or create a space. Deleting a different space keeps your original document available when you return.
- Only workspace administrators can inspect space trash metadata, restore spaces, permanently delete them or empty space trash. This view has no content preview. Both trash levels retain items for 30 days. Restoring content leaves revoked links inactive.
