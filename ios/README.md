# Sauron for iPhone

The native client uses SwiftUI, AVFoundation and the Sauron server on your local network. The grid shows periodically refreshed previews. Opening a camera starts one live player. The client needs iOS 17 or later. No third-party packages or camera passwords are required.

## Run on an iPhone

1. Open `Sauron.xcodeproj` in Xcode on a Mac. Choose the **Sauron** scheme.
2. In **Signing & Capabilities**, select your development team. If Xcode reports an unavailable bundle identifier, replace the app identifier with one you control.
3. Select the connected iPhone and press **Run**. Allow local network access when prompted.
4. Enter the recorder's LAN host name or IP. A bare host uses HTTP port 8090. You can also enter a full origin with an explicit scheme and port. Use the recorder address, never an individual camera URL.

The app remembers the address, column count and sound default on this iPhone. **Settings → Forget recorder** removes the address. Use a trusted home network. Camera previews use a memory-only session and pause while a camera, settings sheet or other app is in front.

## Watch and review

- The grid follows the largest saved server layout, then lists remaining cameras. Pick one, two or three columns. Pull down to refresh.
- Tap a camera for the main feed. Arrows wrap around the same list. Pinch or double-tap to zoom. Drag to move a zoomed image. Close to return to the grid.
- The live controls and arrows stay fully visible for 1.5 seconds, then fade evenly over the next 1.5 seconds. With Reduce Motion on, they disappear after three seconds without fading. Tap the picture while they fade or after they disappear to reveal them safely. They stay visible during Talk, during a warning, or with VoiceOver on.
- Tap the gear on the grid to change **Start single-camera views with sound**. It defaults to on, saves immediately and applies the next time you open a camera or switch with the arrows.
- Tap the speaker to mute or listen for the current visit. That choice lasts through retries, seeking and returning from the background. The grid, video-only cameras and the **LIVE · SD** fallback stay silent. Recordings with audio have a speaker in the header.
- On supported cameras, tap the microphone to start **Talk**. On first use, grant microphone access and tap again. Wait for **Mic live** before speaking. Tap the blue stop button to finish. Talk stops automatically after 30 seconds. Camera audio pauses during Talk to prevent feedback, then returns to your previous listening setting.
- **Light**, **Siren** and **Talk** can run together. Tap the bulb or beacon to start a warning immediately. Each warning has its own 10-second cutoff. Tap its stop button to end it early, even while it connects. Other controls keep running.
- Switching cameras, leaving live view, backgrounding the app or an audio interruption stops the microphone and requests that both warnings stop. The recorder enforces its time limits even if the phone disconnects.
- Choose a date, drag the timeline, pinch to change scale and tap to seek. The bars show recording coverage and motion. Use **Live** to return to the current feed. In landscape the calendar button shows the timeline.
- For correct day boundaries the phone and recorder should use the same time zone.

## Verify in Xcode

Use **Product → Test** on an iPhone simulator to run the synthetic API tests. The fixtures do not contact your recorder. On a device, check portrait and landscape, background and resume, an offline camera, rapid switching, audio, a recording gap and a segment boundary. Confirm the local-network permission denial leads back to a usable connection screen.

The app and tests inherit the server release from `Version.xcconfig`. Use `python scripts/release.py` in the full repository to check version alignment.
