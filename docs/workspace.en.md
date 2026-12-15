# Workspace guide

[简体中文](workspace.md) · [English documentation](../README.en.md#documentation)

The first account you create is the workspace administrator. Each instance runs one workspace. Teams can organize spaces by department, project or type of material.

## Language

English is the initial default for new workspaces and upgrades without a saved language. Knovia also offers Simplified Chinese (简体中文) and Traditional Chinese (繁體中文).

- Administrators can choose the default during setup or under **Settings → System → System settings → Language settings**. Select **Default language** and click **Save default language**. This applies to visitors and members who follow the workspace default.
- Under **Settings → Account → Preferences → Interface language**, choose a language and click **Save preferences**. This changes only your own account across devices, even if you are an administrator.
- Choose **Workspace default** to follow the administrator’s setting. The current language appears in parentheses, as in **Workspace default (English)**. Your device and browser language settings have no effect on this choice.
- When the default changes, members who follow it see the new language on returning to the workspace home page, a page in reading mode or Preferences. If you are editing or have unsaved changes, save your work before refreshing the page. Page content, names and comments stay as written.

## Members and permissions

Workspace administrators invite colleagues, change roles and disable accounts under **Settings → Workspace → Members**. To let people sign up themselves, see [Registration](notifications.en.md#registration).

| Role | Responsibilities |
| --- | --- |
| Workspace administrator | Members, groups, all spaces, registration, mail, space deletion requests and space trash |
| Space administrator | Name, membership, default page access and external sharing for assigned spaces |
| Space member | Read or edit documents according to page permissions and request space deletion |

### Who can create spaces

**Settings → System → System settings → Space creation permissions** sets the default for regular members. Workspace administrators can always create spaces.

Under **Settings → Workspace → Members → Manage**, allow or deny creation for an individual. Select **Use workspace default** to remove the override. A branch icon in the members list indicates inheritance and shows the current decision. Promoting a member to administrator preserves the override for when they return to the member role.

Changing creation permissions leaves existing spaces intact. The creator becomes the space administrator automatically. A workspace administrator can assign someone else. Regular members see only the spaces they manage under **Settings → Workspace → Spaces**. Knovia displays the name for one space, a selector for several, and hides this entry for members who manage none.

### Who can see a page

Add members under **Space settings → Manage space members**, then grant individual or group access in **Page permissions**. When no grant matches a member on a page, Knovia checks its ancestors and finally the space default. When multiple grants match at the same level, the highest applicable permission wins. Workspace administrators and the administrator of that space can always edit.

For example, set the space default to **No access** and grant a project group **Can view** on the project handbook. Group members who belong to the space can read the handbook and its inheriting subpages. Grant **Can edit** on a single chapter when they need to write it together.

## Editing and review

In edit mode, type `/` on a blank line to open the insert menu. Select text to comment on it. Mention a member in the document to trigger an in-app notification. Search supports short Chinese terms, titles, document text and search aliases.

When review is enabled, collaborators edit a draft. Readers and external visitors see the published version until the next publication. A returned or withdrawn draft can be edited again.

- **This review only** is the default. Publishing or discarding the draft turns review off and clears temporary draft members.
- **Ongoing review** keeps review in effect after publication. A manager can turn it off manually.

## External sharing

Anyone with a share link can read without signing in. Check the text, images, attachments and selected chapters first. By default the link exposes only the current published page. Readers see each new published version.

| Sharer | Available scope |
| --- | --- |
| Author with read access to the published page | This page and subpages they created. Other authors must approve each of their chapters by invitation. |
| Workspace or responsible space administrator | Published pages and selected chapters in their scope. Selecting a nested page includes its ancestors along the path. |

Administrators can enable **Automatically include new subpages**. Pages created or copied into a shared branch will join the link. Existing pages moved into it still require manual selection. Turning this off preserves pages already included.

- Select **Shared externally** in the page header to check which links expose it. Restricted source names stay hidden. Only the link creator can copy their own link.
- Under **Received share invitations**, approve, decline or withdraw permission. Authors can withdraw even after losing read access or moving the page out of the original folder. Visitors need an approved path through every chapter to reach a page.
- Turning off **Include subpages** clears that link’s selections, invitations and permissions. Other links may still expose a page after a link is revoked. Check the space overview.
- When an administrator steps down, content shared solely through that role stops being public. Content they can still share as its author remains accessible.

## Import, export and backups

Markdown and Notion exports can bring in page trees, resolvable links and local attachments. Notion accounts, permissions, comments and history stay in Notion. Use the [dedicated converter](docmost-migration.en.md) for Docmost.

Export Markdown as separate pages or combine subpages in tree order. Preserve the directory structure when extracting bundled attachments. Use a [workspace backup](deployment.en.md#backup-and-restore) to migrate accounts, permissions, comments and history too.

## Trash

- Confirm **More → Move to trash** to move the page and its subpages into the space trash. You can inspect the original path, restore the page or delete it permanently.
- Members can request deletion from the space menu. Space administrators can also request it in space settings. The space remains usable during review. A workspace administrator can cancel the request or move the entire space to space trash. Only workspace administrators can restore or permanently delete spaces.
- Both pages and spaces stay in the trash for 30 days. Previously trashed pages keep their original deadlines. Moving content to trash revokes related external shares. Share it again after restoration. Permanent deletion preserves attachments referenced by other pages or historical versions.
