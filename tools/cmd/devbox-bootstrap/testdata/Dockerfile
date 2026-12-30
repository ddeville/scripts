FROM debian:bookworm-slim

# The workstation supplies the editor, shell, Codex and zmx over SSH.
RUN apt-get update && apt-get install -y --no-install-recommends git openssh-server \
    && useradd --create-home --shell /bin/bash dev \
    && install -d -m 700 -o dev -g dev /home/dev/.ssh \
    && mkdir -p /run/sshd
