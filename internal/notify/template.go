package notify

import (
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/morsev/kernus/internal/rules"
)

func FormatSubject(a rules.Alert) string {
	sev := strings.ToUpper(a.Severity)
	if sev == "" {
		sev = "ALERT"
	}
	return fmt.Sprintf("[Kernus][%s] %s — %s (%s)", sev, a.ContainerName, a.EventType, a.HostName)
}

func FormatPlainText(a rules.Alert) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Kernus Alert [%s]\n", strings.ToUpper(a.Severity))
	fmt.Fprintf(&b, "Host: %s\n", a.HostName)
	fmt.Fprintf(&b, "Container: %s (%s)\n", a.ContainerName, shortID(a.ContainerID))
	fmt.Fprintf(&b, "Event: %s\n", a.EventType)
	if a.ExitCode != 0 || a.ExitReason != "" {
		fmt.Fprintf(&b, "Exit: code=%d reason=%s oom=%v\n", a.ExitCode, a.ExitReason, a.OOMKilled)
	}
	fmt.Fprintf(&b, "Summary: %s\n", a.Summary)
	fmt.Fprintf(&b, "Time: %s\n", a.Timestamp.UTC().Format(time.RFC3339))

	if len(a.LogLines) > 0 {
		b.WriteString("\n--- Recent Logs ---\n")
		tail := a.LogLines
		if len(tail) > 25 {
			tail = tail[len(tail)-25:]
		}
		for _, line := range tail {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func FormatShortMessage(a rules.Alert) string {
	icon := "⚠️"
	switch a.Severity {
	case "critical":
		icon = "🚨"
	case "info":
		icon = "✅"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s *Kernus* | %s\n", icon, a.HostName)
	fmt.Fprintf(&b, "Container: `%s`\n", a.ContainerName)
	fmt.Fprintf(&b, "Event: %s\n", a.EventType)
	if a.ExitCode != 0 || a.ExitReason != "" {
		fmt.Fprintf(&b, "Exit: %d (%s)\n", a.ExitCode, a.ExitReason)
	}
	fmt.Fprintf(&b, "%s", a.Summary)
	if len(a.LogLines) > 0 {
		tail := a.LogLines
		if len(tail) > 8 {
			tail = tail[len(tail)-8:]
		}
		b.WriteString("\n\nLast logs:\n")
		for _, l := range tail {
			if len(l) > 160 {
				l = l[:157] + "..."
			}
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return strings.TrimSpace(b.String())
}

func FormatHTML(a rules.Alert) string {
	badgeBg := "#f59e0b"
	switch a.Severity {
	case "critical":
		badgeBg = "#ef4444"
	case "info":
		badgeBg = "#10b981"
	}

	var logsHTML string
	if len(a.LogLines) > 0 {
		tail := a.LogLines
		if len(tail) > 50 {
			tail = tail[len(tail)-50:]
		}
		var escaped []string
		for _, line := range tail {
			escaped = append(escaped, html.EscapeString(line))
		}
		logsHTML = fmt.Sprintf(`
		<div style="margin-top:20px;">
			<div style="font-size:12px;color:#a1a1aa;margin-bottom:6px;text-transform:uppercase;letter-spacing:0.05em;">Recent Container Logs</div>
			<pre style="background:#09090b;color:#e4e4e7;padding:14px;border-radius:8px;border:1px solid #27272a;font-size:12px;line-height:1.5;overflow-x:auto;white-space:pre-wrap;word-break:break-word;">%s</pre>
		</div>`, strings.Join(escaped, "\n"))
	}

	exitRow := ""
	if a.ExitCode != 0 || a.ExitReason != "" {
		exitRow = fmt.Sprintf(`<tr><td style="padding:6px 0;color:#a1a1aa;">Exit</td><td style="padding:6px 0;color:#fafafa;font-family:monospace;">code=%d (%s) oom=%v</td></tr>`,
			a.ExitCode, html.EscapeString(a.ExitReason), a.OOMKilled)
	}

	return fmt.Sprintf(`<!doctype html>
<html>
<body style="margin:0;padding:24px;background:#09090b;color:#fafafa;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;">
	<div style="max-width:640px;margin:0 auto;background:#18181b;border:1px solid #27272a;border-radius:12px;padding:24px;">
		<div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:16px;">
			<span style="font-weight:700;font-size:16px;letter-spacing:0.06em;">KERNUS</span>
			<span style="background:%s;color:#fff;padding:3px 10px;border-radius:999px;font-size:11px;font-weight:600;text-transform:uppercase;">%s</span>
		</div>
		<h2 style="margin:0 0 12px 0;font-size:18px;color:#fafafa;">%s</h2>
		<table style="width:100%%;border-collapse:collapse;font-size:14px;">
			<tr><td style="padding:6px 0;color:#a1a1aa;width:120px;">Host</td><td style="padding:6px 0;color:#fafafa;">%s</td></tr>
			<tr><td style="padding:6px 0;color:#a1a1aa;">Container</td><td style="padding:6px 0;color:#fafafa;font-family:monospace;">%s (%s)</td></tr>
			<tr><td style="padding:6px 0;color:#a1a1aa;">Event</td><td style="padding:6px 0;color:#fafafa;">%s</td></tr>
			%s
			<tr><td style="padding:6px 0;color:#a1a1aa;">Timestamp</td><td style="padding:6px 0;color:#fafafa;">%s</td></tr>
		</table>
		%s
	</div>
</body>
</html>`,
		badgeBg,
		html.EscapeString(strings.ToUpper(a.Severity)),
		html.EscapeString(a.Summary),
		html.EscapeString(a.HostName),
		html.EscapeString(a.ContainerName),
		html.EscapeString(shortID(a.ContainerID)),
		html.EscapeString(a.EventType),
		exitRow,
		html.EscapeString(a.Timestamp.UTC().Format(time.RFC3339)),
		logsHTML,
	)
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
