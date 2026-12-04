"""Exercise the installer download and generated procd reload without touching system paths."""
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


SCRIPT = (Path(__file__).resolve().parents[1] / "scripts/install.sh").read_text()


class InstallerFallbackTest(unittest.TestCase):
    def test_manifest_mirror_fallback_and_binary_verification(self):
        # Run the real selection code and stop before the installer modifies /etc.
        download = SCRIPT.split("# 2. Locate or download binary", 1)[1].split("# Backup existing config", 1)[0]
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            curl = root / "curl"
            curl.write_text("""#!/bin/sh
for arg do
    case "$arg" in https://*) url="$arg";; esac
    dest="$arg"
done
echo "$url" >> "$INSTALL_TMP/requests"
case "$url" in
    https://gh-proxy.com/*SHA256SUMS) echo '<html>error</html>' > "$dest";;
    https://hk.gh-proxy.com/*SHA256SUMS) exit 22;;
    https://ghfast.top/*SHA256SUMS) printf '%s  daed-next-linux-arm64\\n' "$DIGEST" > "$dest";;
    *SHA256SUMS) exit 1;;
    https://gh-proxy.com/*) echo stale > "$dest";;
    *) printf fixture > "$dest";;
esac
""")
            curl.chmod(0o755)
            env = dict(os.environ, INSTALL_TMP=directory, SCRIPT_DIR=directory, REPO="owner/repo",
                       ARCH="arm64", ALT_ARCH="", PATH=directory + os.pathsep + os.environ["PATH"],
                       DIGEST=hashlib.sha256(b"fixture").hexdigest())
            subprocess.run(["sh", "-ec", download], env=env, check=True, capture_output=True)
            self.assertEqual((root / "daed-next-bin").read_bytes(), b"fixture")
            requests = (root / "requests").read_text().splitlines()
            self.assertEqual([u.split("/")[2] for u in requests[:3]],
                             ["gh-proxy.com", "hk.gh-proxy.com", "ghfast.top"])
            env["DIGEST"] = "0" * 64
            result = subprocess.run(["sh", "-ec", download], env=env, capture_output=True)
            self.assertNotEqual(result.returncode, 0)

    def test_reload_uses_pidof_when_pgrep_misses(self):
        reload_body = SCRIPT.split("reload_service() {", 1)[1].split("DAEINITEOF", 1)[0]
        calls = """pgrep() { return 1; }
pidof() { [ "$1" = dae ] && echo '4711 4712'; }
fake_dae() { echo "$@"; }
restart() { echo unexpected; }
PROG=fake_dae
"""
        output = subprocess.check_output(["sh", "-ec", calls + "reload_service() {" + reload_body + "reload_service"], text=True)
        self.assertEqual(output.strip(), "reload 4711")


if __name__ == "__main__":
    unittest.main()
