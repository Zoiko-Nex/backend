// Package mailtemplates renders identity-tenancy's emails (invites, tenant
// credentials); packages/platform/mailer sends them.
package mailtemplates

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

// TenantCredentialsEmail renders credentials and login instructions for a newly onboarded tenant admin.
func TenantCredentialsEmail(adminName, tenantName, loginURL, tenantID, email, tempPassword string) (subject, htmlBody, textBody string) {
	if tenantName == "" {
		tenantName = "ZoikoNex"
	}
	greetName := adminName
	if greetName == "" {
		greetName = "there"
	}

	subject = fmt.Sprintf("Your ZoikoNex login credentials for %s", tenantName)

	textBody = fmt.Sprintf(`Hi %s,

Your tenant account for %s has been provisioned on ZoikoNex Operations Console.

Here are your administrator login details:
Console URL: %s
Tenant ID: %s
Email: %s
Temporary Password: %s

Please sign in and change your temporary password upon first login.

— The ZoikoNex Team`, greetName, tenantName, loginURL, tenantID, email, tempPassword)

	eName := html.EscapeString(greetName)
	eTenant := html.EscapeString(tenantName)
	eURL := html.EscapeString(loginURL)
	eTenantID := html.EscapeString(tenantID)
	eEmail := html.EscapeString(email)
	ePassword := html.EscapeString(tempPassword)

	htmlBody = fmt.Sprintf(`<!doctype html>
<html>
  <body style="margin:0;padding:0;background:#f4f5f7;font-family:Segoe UI,Roboto,Helvetica,Arial,sans-serif;">
    <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" style="padding:32px 0;">
      <tr>
        <td align="center">
          <table role="presentation" width="520" cellpadding="0" cellspacing="0" style="background:#ffffff;border-radius:12px;padding:36px;box-shadow:0 4px 12px rgba(0,0,0,0.05);">
            <tr><td style="font-size:22px;font-weight:700;color:#0f172a;padding-bottom:12px;">ZoikoNex Operations Console Credentials</td></tr>
            <tr><td style="font-size:15px;color:#475467;line-height:1.6;padding-bottom:20px;">
              Hi %s,<br><br>
              Your tenant account <strong>%s</strong> has been successfully provisioned. You have been designated as a Tenant Administrator.
            </td></tr>
            <tr><td style="padding-bottom:20px;">
              <table role="presentation" width="100%%" style="background:#f8fafc;border:1px solid #e2e8f0;border-radius:8px;padding:16px;font-family:Courier New,monospace;font-size:13px;color:#1e293b;">
                <tr><td style="padding:4px 0;"><strong>Console URL:</strong> <a href="%s" style="color:#0284c7;">%s</a></td></tr>
                <tr><td style="padding:4px 0;"><strong>Tenant ID:</strong> %s</td></tr>
                <tr><td style="padding:4px 0;"><strong>Admin Email:</strong> %s</td></tr>
                <tr><td style="padding:4px 0;"><strong>Temporary Password:</strong> <span style="background:#e0f2fe;color:#0369a1;padding:2px 6px;border-radius:4px;font-weight:bold;">%s</span></td></tr>
              </table>
            </td></tr>
            <tr><td style="padding-bottom:24px;">
              <a href="%s" style="display:inline-block;background:#0284c7;color:#ffffff;text-decoration:none;font-size:15px;font-weight:600;padding:12px 24px;border-radius:8px;">Sign in to Console</a>
            </td></tr>
            <tr><td style="font-size:13px;color:#94a3b8;line-height:1.5;">
              For security, please change your temporary password immediately after your first sign in.<br>
              If you have any questions, contact platform support.
            </td></tr>
          </table>
        </td>
      </tr>
    </table>
  </body>
</html>`, eName, eTenant, eURL, eURL, eTenantID, eEmail, ePassword, eURL)

	return subject, htmlBody, textBody
}
