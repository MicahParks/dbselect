cask "dbselect" do
  arch arm: "arm64", intel: "x64"

  version "{{version}}"
  sha256 arm:   "{{macArm64Sha256}}",
         intel: "{{macX64Sha256}}"

  url "https://dl.dbselect.app/builds/#{version}/dbSelect-#{version}-mac-#{arch}.dmg"
  name "dbSelect"
  desc "Database client with charts, dashboards, and an MCP server"
  homepage "https://dbselect.app/"

  depends_on macos: :ventura

  app "dbSelect.app"
  binary "#{appdir}/dbSelect.app/Contents/Resources/dbselect"

  zap trash: [
    "~/Library/Application Support/dbselect",
    "~/Library/Preferences/app.dbselect.desktop.plist",
    "~/Library/Saved Application State/app.dbselect.desktop.savedState",
  ]
end
