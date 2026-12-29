// Package mailtemplates renders identity-tenancy's emails (invites, password
// links); packages/platform/mailer sends them.
package mailtemplates

import (
	"fmt"
	"html"
	"strings"
	"time"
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

// PasswordLinkEmail carries the link with which a person chooses a password:
// their first one (setup), or a new one.
func PasswordLinkEmail(fullName, email, link string, setup bool, validFor time.Duration) (subject, htmlBody, textBody string) {
	n := notice{name: fullName, button: "Reset password", link: link,
		title: "Reset your ZoikoNex password",
		lines: []string{"We received a request to reset the password of " + email + ".",
			"The link works once, for " + duration(validFor) + "."},
		after: "If you did not ask for this, ignore this email. Your password stays as it is."}
	if setup {
		n.title, n.button = "Set your ZoikoNex password", "Set password"
		n.lines[0] = "Your ZoikoNex account " + email + " is ready. Choose a password to sign in."
		n.after = "If you were not expecting this, ignore this email."
	}
	return n.render()
}

// PasswordChangedEmail tells a person that their password was changed.
func PasswordChangedEmail(fullName, email, resetLink string) (subject, htmlBody, textBody string) {
	return notice{name: fullName, button: "Reset it again", link: resetLink,
		title: "Your ZoikoNex password was changed",
		lines: []string{"The password of " + email + " was changed, and every open session was ended.", "If this was you, there is nothing to do."},
		after: "If it was not you, reset your password again now and tell your administrator."}.render()
}

// notice is a short account email with one button.
type notice struct {
	name, title, button, link, after string
	lines                            []string
}

func (n notice) render() (subject, htmlBody, textBody string) {
	name := n.name
	if name == "" {
		name = "there"
	}
	textBody = fmt.Sprintf("Hi %s,\n\n%s\n\n%s:\n%s\n\n%s\n\nThe ZoikoNex team", name, strings.Join(n.lines, "\n"), n.button, n.link, n.after)
	body := ""
	for _, l := range n.lines {
		body += "<p style=\"margin:0 0 12px;\">" + html.EscapeString(l) + "</p>"
	}
	link := html.EscapeString(n.link)
	htmlBody = fmt.Sprintf(`<!doctype html>
<html>
  <body style="margin:0;padding:32px 12px;background:#f4f5f7;font-family:Segoe UI,Roboto,Helvetica,Arial,sans-serif;">
    <div style="max-width:480px;margin:0 auto;background:#ffffff;border-radius:12px;padding:32px;font-size:15px;color:#475467;line-height:1.6;">
      <h1 style="font-size:20px;color:#101828;margin:0 0 16px;">%s</h1>
      <p style="margin:0 0 12px;">Hi %s,</p>
      %s
      <p style="margin:20px 0;"><a href="%s" style="display:inline-block;background:#0369a1;color:#ffffff;text-decoration:none;font-weight:600;padding:12px 24px;border-radius:8px;">%s</a></p>
      <p style="font-size:13px;color:#667085;margin:0 0 12px;">If the button does not work, open this address:<br><span style="word-break:break-all;">%s</span></p>
      <p style="font-size:13px;color:#667085;margin:0;">%s</p>
    </div>
  </body>
</html>`, html.EscapeString(n.title), html.EscapeString(name), body, link, html.EscapeString(n.button), link, html.EscapeString(n.after))
	return n.title, htmlBody, textBody
}

func duration(d time.Duration) string {
	if h := int(d.Hours()); h >= 1 {
		return fmt.Sprintf("%d hours", h)
	}
	return fmt.Sprintf("%d minutes", int(d.Minutes()))
}
