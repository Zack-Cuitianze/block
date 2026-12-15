# dmgbuild settings for the Block drag-to-install window.
# Invoked by scripts/release/package-release.mjs:
#   dmgbuild -s settings.py -D app=<Block.app> -D background=<tiff> Block <out.dmg>
import os.path

app = defines["app"]  # noqa: F821 - injected by dmgbuild
app_name = os.path.basename(app)

volume_name = "Block"
# macOS 10.15+ can mount LZMA images. Block itself requires macOS 13.
format = "ULMO"
filesystem = "HFS+"
files = [app]
# Use a single-space symlink name (the Chromium/Brave DMG convention) so Finder
# renders the universal macOS Applications folder icon without a hardcoded
# English "Applications" label on non-English systems.
symlinks = {" ": "/Applications"}
background = defines["background"]  # noqa: F821

show_status_bar = False
show_tab_view = False
show_toolbar = False
show_pathbar = False
show_sidebar = False
window_rect = ((200, 160), (640, 460))
default_view = "icon-view"
show_icon_preview = False
include_icon_view_settings = True
arrange_by = None
icon_size = 96
text_size = 12
label_pos = "bottom"
icon_locations = {app_name: (152, 96), " ": (488, 96)}
