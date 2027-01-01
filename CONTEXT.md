# CardputerZero Orca Bots

A standalone Go GUI client for M5Stack CardputerZero that connects to paired remote Orca hosts to browse and chat with Orca Bots.

## Language

**CardputerZero App**:
The standalone Go GUI application (`cardputer-orca-bot`) packaged for CardputerZero's APPLaunch launcher.
_Avoid_: 插件, Plugin

**Orca CLI**:
The local command-line client executable invoked by the CardputerZero App to communicate with paired remote Orca hosts, without running a local Orca server runtime on the handheld.
_Avoid_: Orca Server, Orca Runtime

**Managed Orca CLI**:
An Orca CLI installation provisioned and maintained exclusively by the CardputerZero App when no pre-existing Orca CLI is available on the device.
_Avoid_: Embedded Orca, System Orca
