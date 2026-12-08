# freeSSHd (Go)

An SSH / SFTP / SCP / Telnet server for Windows, rewritten in Go and compatible with the original `FreeSSHDService.ini`.

See [go/README.md](go/README.md) for building, running and migrating from the original freeSSHd.

## Original C++ source code

FreeSSHd was once a good SSH server for Windows operating system. It still works and being used in production by many companies.

But the project seems to be abandoned. The website at <http://www.freesshd.com/> is neglected, and the tool hasn't been updated since 2009.

I found the source codes online and decided to publish it here to preserve it, in case the original website goes completely down. And maybe even fix some small stuff here and there, who knows. Let's do this together - contributions are very welcome.

I'm in no way associated with FreeSSHd or the authors. Just saving the source codes here for future generations. The license is MIT means I'm not violating anything by publishing it here.

The original C++/ATL source code has been removed from the main branch and is preserved in the tag
[`legacy-cpp`](https://github.com/phymach/freesshd/tree/legacy-cpp).
