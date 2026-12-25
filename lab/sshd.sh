#!/bin/sh
set -eu
ssh-keygen -A
# Only client1 receives this lab identity and a pinned copy of the server key.
if [ ! -f /keys/id_ed25519 ]; then
    ssh-keygen -q -t ed25519 -N '' -f /keys/id_ed25519
fi
printf '[proxy]:2222 %s\n' "$(cat /etc/ssh/ssh_host_ed25519_key.pub)" > /keys/known_hosts
mkdir -p /home/user/.ssh
cp /keys/id_ed25519.pub /home/user/.ssh/authorized_keys
chown -R user:user /home/user/.ssh
exec /usr/sbin/sshd -D -e -h /etc/ssh/ssh_host_ed25519_key -o PasswordAuthentication=no -o KbdInteractiveAuthentication=no \
    -o PermitRootLogin=no -o AllowUsers=user -o DisableForwarding=yes
