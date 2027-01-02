---
status: accepted
---

# Disable Voice Input Until Device Runtime Is Proven

Voice Input is disabled in the shipped CardputerZero App. The app is keyboard/IME-only again, sets `microphone: false`, does not initialize audio capture or ASR, and ships no voice helper/model runtime. Empty Orca bot chats are hidden directly from `orca bot chats` metadata rather than verified through per-chat `orca agent list/show` calls, keeping startup and refresh responsive.

## Considered Options

- **Ship managed local Vosk provisioning and a persistent ASR helper**: Rejected for now because real-device runs still reported slow startup/provisioning, missing captured audio, and language/model errors. These failures made the input path unreliable and increased memory/runtime complexity.
- **Keep Voice Input opt-in but initialized in the default binary**: Rejected because configuration and dormant controllers still enlarged the shipped surface without providing a dependable user path.
- **Verify suspicious blank chats through `orca agent list/show` before hiding them**: Rejected because repeated session probes caused multi-second startup/refresh delays and allowed empty conversations to reappear when lookup results were incomplete.

## Consequences

- The default build and UI are keyboard-only; Tab has no Voice Input meaning in chat.
- Audio capture, ASR providers, model downloads, and helper packaging are excluded from the default application.
- `Chat.IsSuspiciousBlank()` sessions are hidden consistently during initial loads and refreshes without extra Orca agent commands.
- Re-enabling Voice Input requires fresh CardputerZero hardware evidence for capture, ASR latency, memory use, failure recovery, and offline packaging before implementation returns to the main tree.
