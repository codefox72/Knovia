# Registration approval and notifications

[简体中文](notifications.md) · [English documentation](../README.en.md#documentation)

Open **Settings → Account → Notification preferences**. Choose email, direct messages, both, or neither for each event. All **42 in-app notification types** stay in your inbox under the usual access rules. Sign-in security emails are independent.

- Select the checkbox in a column heading to change all available options in the current category. A dash in the checkbox means some are selected. Select an event name to preview delivery, then **Save notification preferences**.
- Pausing a channel cancels its queued deliveries and keeps your selections. Resuming applies only to new notifications. **Reset to defaults** clears optional subscriptions without removing your account binding. Save to apply, or undo your edits.
- Upgrades preserve existing email and direct message subscriptions. Review assignments, transfers and interruptions can now be selected separately, as can space deletion outcomes. New options start unselected. Only eligible administrators see role-specific alerts.

## Test SMTP

In **Settings → Workspace → Email and Webhook → Mail service**, a workspace administrator enters the host, port, encryption method and sender address. For authenticated SMTP, also enter the username and password and select TLS or STARTTLS.

- **Test connection** checks the current form values, encryption and sign-in without saving settings or sending mail. Leave the password blank to reuse it if the host, port, encryption and username are unchanged.
- **Send test email** uses saved settings. To verify sender acceptance and delivery, save the settings, enter a recipient and send a test email.

## Registration

Workspace administrators manage registration, approvals and allowed email domains under **Settings → System → System settings → Registration**.

- **Allow registration with email verification** controls the registration link. New workspaces hide **Register** on the sign-in page by default. First configure the SMTP host, sender address and public site URL under **Settings → Workspace → Email and Webhook → Mail service**. Then turn on registration. Temporary mail outages leave the registration link visible.
- **Require administrator approval for registration** is on by default, including after upgrades. When it is off, new users can sign in after verifying their email, entering a name and setting a password. Administrators must still process pending requests. Invited members continue to use the invitation process.
- **Allowed email domains** starts blank and accepts valid email addresses from any domain. For example, enter `gmail.com, example.com` to allow only those two domains. Separate entries with commas, semicolons, spaces or line breaks. Chinese commas and semicolons also work. Saving removes duplicates and ignores case. List subdomains such as `mail.example.com` separately. Wildcards, full email addresses and URLs are unsupported. Clear the list and save to remove the restriction.

Knovia checks the current domain list when sending a verification email, completing registration with a code or link, and approving a request. Pending requests survive list changes. Administrators can decline requests from newly excluded domains or update the list before approving them. Existing users can still sign in and administrators can invite people directly. The registration page prompts users to change an ineligible address without revealing the full list.

With approval enabled, users see **Awaiting administrator approval** after submitting the form and verifying their email. Pending requests are stored separately with only a hash of the password. Applicants cannot sign in or reset their password and stay out of the member directory. While a request is pending, the same address cannot register again or receive an invitation.

Administrators can review names, addresses and submission times in **Notifications** or **Settings → Workspace → Members → Pending registration requests**. Approval creates a regular member who can sign in with the original password. Declining deletes the request. Both decisions clear the task for all administrators and trigger an attempt to email the result. If someone tries to process a request twice, Knovia reports that it was already handled or expired.

<a id="mattermost-direct-messages"></a>

## Direct messages

Choose one authorized Mattermost, Slack or Rocket.Chat connection. Use your Slack member ID or your Mattermost or Rocket.Chat username. See [platform configuration](deployment.en.md#webhook).

For example, an administrator allows the Engineering group to use the HQ connection for mentions and comment replies in the Product Manual space. Lin verifies `@lin.lan` and selects mentions only. A mention in Product Manual now reaches both Lin’s inbox and Mattermost. A comment reply or a mention in another space follows the usual inbox rules without a direct message.

1. Open **Settings → Account → Notification preferences → Connect**. If you see **No access**, ask a workspace administrator to [configure and authorize a connection](deployment.en.md#webhook). If you are already on the access list and the connection is off, ask the administrator to enable it.
2. Choose a connection and enter your username or Slack member ID. Request a test direct message and return its six-digit code in the same login session within five minutes. Select **Verify account**. Tests are limited to one per minute per user and per destination. Never share the code.
3. Choose your notifications in the **DM** column, enable direct messages and save. With one available connection, you can preselect the types it allows. With several, link one first. Types marked **Restricted** are blocked by the workspace administrator for that connection.
4. To change the recipient, select **Manage**. Changing or unbinding the account cancels queued messages and clears the old subscriptions. Verify the new account and select its notifications. Verification lasts 90 days. Unbind before changing an account or leaving an organization.

Direct messages support 26 types. Administrators authorize connections, users or groups, spaces and event types. Restrictions still apply when members select all. Delivery uses the recipient’s language and includes a generic reminder and, when configured, a link to the inbox. It omits document titles, text, comments, attachments, passwords and public links. Delivery leaves the inbox item unread.

A member may have both individual and group access. Losing the last grant stops forwarding. Knovia never selects another connection automatically. A reinstated grant requires the member to opt in again. Losing read access cancels pending notifications about that page, even if access is later restored. Only invitations to join, opening a space and closing a request when the space becomes private qualify as space updates. Knovia rechecks space management permissions before sending page access requests or space quota alerts.

Temporary failures use retry intervals of 1, 5 and 30 minutes. HTTP 429 pauses all deliveries and tests on that connection, including after a restart. Other connections continue to work. Knovia honors `Retry-After` up to 24 hours. A retry can deliver a duplicate if a request times out or Knovia cannot save the result. When a member tests a personal binding, an explicit recipient or connection rejection pauses only the existing binding under test. A recipient rejection during live delivery pauses only the affected binding. If the receiver rejects an enabled connection during live delivery or a workspace administrator’s connection test, Knovia disables that connection and alerts workspace administrators in their inboxes.

## Dashboard and unread notifications

[My dashboard](workspace.en.md#plan-your-day-on-the-dashboard) counts work based on its current status. After you mark all messages as read, a draft still needs your review. Completing the review removes it from **To do**. Opening the dashboard sends no additional notifications, emails or direct messages.

Workspace administrators handle [template copies](workspace.en.md#submitting-a-template-for-workspace-review) in **Manage space templates → Review template copies**. Submitters can check the outcome in **My submissions** in the original library. Submission and review update the status in place without sending in-app alerts, emails or direct messages.

<a id="in-app-events-and-email-options"></a>

## Notification types and delivery channels

In **Notifications** on the sidebar, mark one event or all events as read. **Share invitations** collects incoming invitations and shares read status with **All**. The table lists optional channels alongside the inbox. DM requires an authorized connection and a verified recipient.

| Category | Event | Recipient and trigger | External channels |
| --- | --- | --- | --- |
| Collaboration | Mention `mention` | Newly mentioned readers when the published page is saved or a draft is published. Existing mentions do not repeat. | Email, DM |
| Collaboration | Comment reply `commentReply` | The thread starter when someone replies. Opens the discussion. | Email, DM |
| Collaboration | Resolved comment `commentResolved` | The thread starter when someone else resolves the discussion. | Email, DM |
| Collaboration | Reopened comment `commentReopened` | The thread starter when someone else reopens the discussion. | Email, DM |
| Review | Assignment `reviewRequest` | Reviewers assigned to the round at submission. Changing the list alone sends nothing. After the round, the event shows the outcome and links to review history. | Email, DM |
| Review | Transfer `reviewInvite` | The new owner when an administrator transfers a draft whose owner can no longer participate. | Email, DM |
| Review | Blocked review `reviewBlocked` | Eligible owners and managers when review cannot continue. If the owner becomes ineligible, people with transfer rights receive the task. It clears when resolved. | Email, DM |
| Review | Outcome `reviewResult` | The draft owner when the draft is returned or published. Partial approvals and voluntary withdrawals send no result. | Email, DM |
| Review | Feedback `reviewComment` | The owner when someone adds separate feedback. Opens the relevant comment. | Email, DM |
| Review | Draft membership `draftMember` | Newly added draft members. | Email, DM |
| Sharing | External invitation `shareInvite` | Authors invited to approve a share. Grouped by link and author. Adding pages triggers a new alert. For a fixed delivery, authors approve the specified versions. Replacing a version before publication invites the affected authors again. | Email, DM |
| Sharing | Page made public `pageShared` | The creator, if still able to read the page, when someone else first makes it public. Includes selected subpages and automatically added pages, grouped by author. | Email, DM |
| Sharing | Decision `shareResult` | The sharer receives a summary of approvals, declines and withdrawals that leave the public scope unchanged. | Email, DM |
| Sharing | Expiring link `shareExpiry` | The creator receives a reminder one day before expiry when more than 24 hours remained at creation or rescheduling. A fixed delivery starts the clock at preparation. Reminders can arrive while approval is pending and survive publication. If a different manager reduces the time left to 24 hours or less, the creator gets an immediate reminder. Email links to the private notification and omits the page title, password and guest link. Changing the deadline clears the old reminder. Delivery stops on revocation, expiry or loss of access. | Email, DM |
| Sharing | Revocation `shareRevoked` | The creator receives a notice when another manager revokes the link individually or in bulk under a password rule, or when an author withdraws approval and removes an active page from the share. | Email, DM |
| Watching | Page update `pageWatch` | Page, branch and space watches share a daily digest in Beijing time. Bulk imports are grouped. Muted and inaccessible pages are excluded. Comparisons require history access. | Email, DM |
| Verification | Content verification `pageVerification` | Owners receive assignment, content change, upcoming deadline and expiry alerts. Space managers receive a handover alert if the owner loses eligibility. A batch transfer sends one summary to the new owner. Email shows the count only. In-app details list only pages the recipient still owns and can read and edit. | Email, DM |
| Feedback | Page feedback `pageFeedback` | New issues go to the eligible document owner, or to space managers when no owner qualifies. A fix or decline reaches the submitter only while they can still read the page. Helpful votes create no work. A bulk transfer summarizes the handover without sending previous reports individually. | Email, DM |
| Tasks | Page task `pageTask` | The current assignee receives the published assignment or reassignment and any enabled reminders one day before and one day after the due date. Completion reports go to the assigning editor or an eligible space manager. Email links to the signed-in workspace and omits task details. | Email, DM |
| Permissions | Page access request `pageAccessRequest` | The space administrators who can act receive one task per pending request. A decision clears the task for all administrators. | Email, DM |
| Permissions | Page access decision `pageAccessResult` | Applicants who can currently read the page receive approval, decline or expiry notices. Hidden pages stay undisclosed. | Email, DM |
| Operations | Backup issue `backupFailure` | Current workspace administrators see first and repeat warnings for backup, verification or cleanup failures and paused destinations. Open the alert to check automatic backups. | Email |
| Storage | Personal quota across spaces `personalQuota` | The user when their combined usage across all spaces reaches a warning threshold. | Email, DM |
| Storage | Member quota in a space `memberQuota` | The member when their usage in one space reaches a warning threshold. | Email, DM |
| Storage | Space quota `spaceQuota` | The current space managers when total usage in their space reaches a warning threshold. | Email, DM |
| Space | Space activity `spaceUpdate` | Members or managers involved in applications, invitations, denials, changes to authorized groups or space deletion. When a space manager changes their own member quota, the other current manager is notified. | Email, DM |
| Space | Immediate deletion `spacePurged` | The requester receives confirmation when immediate permanent deletion applies. | Email |
| Space | New membership `spaceMember` | Newly added space members. Repeated additions do not trigger duplicate alerts. | Email, DM |
| Space | Request canceled `spaceDeletionCancelled` | The requester when an administrator cancels a deletion request. | Email |
| Space | Space trashed `spaceTrashed` | The requester receives the decision, 30-day retention period and restoration instructions. | Email |
| Administration | Space deletion `spaceDeletion` | Active workspace administrators other than the requester. The task clears after a decision. | Email |
| Account | Identity linked `identityLinked` | The member after explicitly confirming a link. Open Sign-in methods to review it. | Security email |
| Account | Identity unlinked `identityUnlinked` | The member after unlinking. The notice includes the provider name and the time. | Security email |
| Account | API credential created `apiCreated` | The owner gets the credential number and expiry. Open **API credentials** to review it. | Inbox only |
| Account | API credential rotated `apiRotated` | The owner receives a notice. The previous value stops working immediately. | Inbox only |
| Account | API credential revoked `apiRevoked` | The owner revokes the credential or a workspace administrator disables the integration and revokes active credentials. | Inbox only |
| Account | API request failed `apiFailure` | The owner sees the operation and status of a denied or rate-limited request for a recognized credential. Repeated failures for that credential are grouped over five minutes. | Inbox only |
| Account | Provider disabled `providerDisabled` | Active members linked to that provider. Use local sign-in or password recovery. | Security email |
| Administration | Provider failure `providerFailure` | Active workspace administrators after two consecutive failures within ten minutes. Alerts for one provider are combined and clear on recovery or deactivation. | Email |
| Administration | Direct message connection disabled `mattermostFailure` | Active workspace administrators when the receiver rejects the connection. The alert clears after successful verification. | Email |
| Administration | Space group delivery failure `groupHookFailure` | Rejection or exhausted retries alert space managers. If a rejected workspace retest suspends an active approval, workspace administrators receive the alert. Repeated failures share one alert per recipient and scope. Success clears the alert when no exhausted items remain. See [delivery logs](deployment.en.md#pausing-and-troubleshooting). | Email |
| Administration | Registration `signupApproval` | Active workspace administrators after form submission and email verification. The task clears after a decision. | Email |

Knovia sends a sign-in security email only if SMTP is configured and it has proof that the member controls the local mailbox. Members establish that proof by redeeming a mailed invitation, completing email signup with any required approval, or using an emailed link to reset their password. First administrator setup, manual invitation approval and an external identity alone do not confirm the address. Upgrades leave unknown addresses unverified. Completing a password reset through the mailbox enables future security emails. Earlier events remain available in the inbox and are never mailed retroactively.

Security emails for sign-in changes are independent of collaboration preferences. A successful test or ordinary sign-in sends no notice. Members can still check their inbox when SMTP is unavailable. Failed security deliveries retry with increasing delays up to one hour between attempts. Suspending an account cancels pending deliveries. Review restored mail before resuming it. See [Third-party sign-in](deployment.en.md#third-party-sign-in).

Knovia checks quotas when a write increases actual usage. Temporary upload reservations are excluded. It sends the alert for the highest threshold reached, starting at the configured warning level (80% by default), then 90% and 100%. Each recipient receives at most one alert per quota and level in any 24-hour period.

When **This review only** ends in publication, a temporary draft owner who can still read the published page can see the result even after the temporary list is cleared. The notification links only to the published page. It grants no access to the draft or feedback. Historical publications do not generate retroactive notifications.

## Delivery and privacy

- [Archiving a page](workspace.en.md#archiving-and-restoring-pages) pauses watch digests, verification reminders and new feedback on that page. Pending reports leave the queue until the page is restored. Knovia then checks current ownership and access before displaying open items again. Canceled digests are not replayed. Recipients may still have messages that were already delivered.

- Knovia combines replies posted close together in one discussion. Watched pages produce one daily email per person at midnight Beijing time the next day, only when updates exist. Ordinary edits, autosaves and individual approvals do not each send email.
- Collaboration emails direct recipients to sign in. They exclude draft contents, comment text, applicant email addresses, public links and passwords. Before displaying notifications or sending pending tasks, Knovia rechecks access and task status. Completed or expired tasks no longer generate email.
- If the SMTP host, sender address or site URL is missing, the email column shows **Not set up**. Email controls, including category checkboxes, are disabled. Ask a workspace administrator to complete **Settings → Workspace → Email and Webhook → Mail service**, then refresh the page. Editing DM preferences preserves previous email subscriptions.
- Replies, reviews, sharing, watched pages and registration approvals use a persistent database queue. Delivery resumes after restart and makes up to three attempts. Disabling an option cancels its queued mail. Mention and space deletion approval emails still send asynchronously after commit.
- Registration verification, approval decisions, invitations, password recovery, password changes or resets, account suspension and administrator test emails are independent of notification preferences. Approval results and account changes trigger asynchronous delivery after a successful operation. Mail failures leave the operation in effect.

See [registration approval](../internal/knovia/signup_approval.go), [preferences](../internal/knovia/notification_channels.go), [events and queue](../internal/knovia/activity.go), [mail delivery](../internal/knovia/notification_delivery.go) and the [notification preferences interface](../web/notification-channels.js).
