#!/bin/zsh
set -eu
umask 077
cd "${0:A:h}"
swiftc -parse-as-library Pixels.swift Controls.swift -o screen.next
swiftc -parse-as-library vision.swift -o vision.next
swiftc ax.swift -o ax.next
swiftc desk.swift -o desk.next
swiftc inventory.swift -o inventory.next
./inventory.next
for name in screen vision ax desk inventory; do
    mv -f "$name.next" "$name"
done
