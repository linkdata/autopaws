# V4L2 ABI evidence

`sz.c` measures the sizes, alignments, fields and ioctl/flag constants used by the
Go V4L2 declarations against `<linux/videodev2.h>`. It opens no device and
executes no ioctl.

`abi-linux-lp64.txt` records the 116 type, field, ioctl, format and colorimetry
measurements for the LP64 little-endian ABI shared by the supported amd64/arm64
targets. The source `/usr/include/linux/videodev2.h` SHA-256 is
`1ed9b5a4bc200974dcb144c6fb508d754d036ee2ddce9ff64a019863ab1ae477`.

From the repository root, reproduce the fixture with:

```sh
gcc -std=c11 -Wall -Wextra -Werror -o /tmp/autopaws-v4l2-abi v4l2/testdata/sz.c
/tmp/autopaws-v4l2-abi > /tmp/autopaws-v4l2-abi.txt
diff -u v4l2/testdata/abi-linux-lp64.txt /tmp/autopaws-v4l2-abi.txt
```

`TestABIFromLinuxHeaders` compares the Go declarations/constants against every
fixture entry. Compile-time assertions independently pin every named field's
offset, struct size and alignment, including during Linux arm64 cross-builds.
The two supported targets use the LP64 little-endian Linux UAPI representation.

Header checks and cross-compilation do not validate capture hardware.
