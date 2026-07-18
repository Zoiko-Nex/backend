package mailer

import (
	"fmt"
	"html"
)

// InviteEmail renders the subject, HTML and plain-text bodies for a user
// invitation. acceptURL is the tokenized link the invitee follows to set their
// password; orgName is the display name of the inviting organisation/brand.
func InviteEmail(fullName, acceptURL, orgName string) (subject, htmlBody, textBody string) {
	if orgName == "" {
		orgName = "ZoikoNex"
	}
	greetName := fullName
	if greetName == "" {
		greetName = "there"
	}

	subject = fmt.Sprintf("You've been invited to %s", orgName)

	textBody = fmt.Sprintf(`Hi %s,

You've been invited to join %s on ZoikoNex.

Set your password and activate your account here:
%s

This link will expire, so please use it soon. If you weren't expecting this
invitation you can safely ignore this email.

— The %s team`, greetName, orgName, acceptURL, orgName)

	// Escape all interpolated values for the HTML body. acceptURL goes into an
	// href, so it is escaped too; tokens are URL-safe hex and unaffected.
	eName := html.EscapeString(greetName)
	eOrg := html.EscapeString(orgName)
	eURL := html.EscapeString(acceptURL)

	htmlBody = fmt.Sprintf(`<!doctype html>
<html>
  <body style="margin:0;padding:0;background:#f4f5f7;font-family:Segoe UI,Roboto,Helvetica,Arial,sans-serif;">
    <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" style="padding:32px 0;">
      <tr>
        <td align="center">
          <table role="presentation" width="480" cellpadding="0" cellspacing="0" style="background:#ffffff;border-radius:12px;padding:40px;">
            <tr><td style="font-size:20px;font-weight:600;color:#101828;padding-bottom:16px;">You're invited to %s</td></tr>
            <tr><td style="font-size:15px;color:#475467;line-height:1.6;padding-bottom:24px;">
              Hi %s,<br><br>
              You've been invited to join <strong>%s</strong> on ZoikoNex. Click below to set your password and activate your account.
            </td></tr>
            <tr><td style="padding-bottom:24px;">
              <a href="%s" style="display:inline-block;background:#4f46e5;color:#ffffff;text-decoration:none;font-size:15px;font-weight:600;padding:12px 24px;border-radius:8px;">Accept invitation</a>
            </td></tr>
            <tr><td style="font-size:13px;color:#98a2b3;line-height:1.6;">
              This link will expire soon. If the button doesn't work, copy this URL into your browser:<br>
              <span style="color:#4f46e5;word-break:break-all;">%s</span><br><br>
              If you weren't expecting this invitation, you can safely ignore this email.
            </td></tr>
          </table>
        </td>
      </tr>
    </table>
  </body>
</html>`, eOrg, eName, eOrg, eURL, eURL)

	return subject, htmlBody, textBody
}
