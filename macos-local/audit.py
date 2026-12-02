"""Check the complete signed personal app, not just its client entrypoints."""
from pathlib import Path
import re
import sys


def audit(app):
    terms = re.compile(rb"multica\.ai|posthog\.com|posthog-js|googletagmanager\.com|google-analytics\.com|discord\.gg/W8gYBn226t|https?://github\.com/multica-ai/|api\.qoder\.com|logos\.composio\.dev|backend\.composio\.dev|api\.mobbin\.com|api\.telegram\.org|ilinkai\.weixin\.qq\.com|novac2c\.cdn\.weixin\.qq\.com|api\.resend\.com", re.I)
    removed_features = (
        b"/repos/multica-ai/multica/releases/", b"api.github.com/repos/", b"stargazers_count",
        b"/api/me/star-prompt/", b"POST /api/skills/:id/refresh", b"GET /api/runtimes/:id/update",
        b"clawhub.ai", b"multica skill refresh <", b"multica runtime update <",
        *(b"handler.(*Handler)." + name for name in
          (b"RefreshSkill", b"SearchSkills", b"ClaimStarPromptShowing", b"MarkStarPromptStarred", b"InitiateUpdate")),
    )
    notices = {n: (Path(__file__).resolve().parents[1] / n).read_bytes() for n in ("LICENSE", "NOTICE")}
    count = 0
    excluded = 0
    errors = []
    for f in app.rglob("*"):
        if f.is_symlink():
            if not f.resolve().is_relative_to(app.resolve()):
                errors.append(f"external symlink: {f.relative_to(app)}")
            continue
        if not f.is_file():
            continue
        data = f.read_bytes()
        count += 1
        if f.name in notices and data == notices[f.name]:
            excluded += 1
            continue
        matches = {m[0].decode() for m in terms.finditer(data)}
        matches.update(term.decode() for term in removed_features if term in data)
        if matches:
            errors.append(f"{f.relative_to(app)}: {sorted(matches)}")
    if count < 100 or not (app / "Contents/Resources/web/apps/web/.next/server").is_dir():
        errors.append("not a complete native application")
    if errors:
        raise SystemExit("\n".join(errors))
    print(f"PASS: {count} files; {excluded} byte-identical legal notices")


if __name__ == "__main__":
    audit(Path(sys.argv[1]))
