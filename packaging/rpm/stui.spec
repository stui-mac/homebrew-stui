# stui RPM spec — installs a prebuilt, static Go binary from the release
# tarball produced by scripts/package-release.sh.
#
# This spec is parameterized; build with:
#   rpmbuild --define "_stui_version 1.2.3" \
#            --define "_stui_tarball stui-v1.2.3-linux-amd64.tar.gz" \
#            --target x86_64 -bb packaging/rpm/stui.spec
#
# See scripts/build-rpm.sh and .github/workflows/release.yml for usage.

%{!?_stui_version: %global _stui_version 0.0.0}
%{!?_stui_tarball: %global _stui_tarball stui-%{_stui_version}.tar.gz}

# The release tarball ships a prebuilt static binary; there is no compiled
# debug info to extract.
%global debug_package %{nil}

Name:           stui
Version:        %{_stui_version}
Release:        1%{?dist}
Summary:        Terminal SSH/SFTP client with FIDO2/YubiKey support

License:        Apache-2.0
URL:            https://github.com/noel/stui
Source0:        %{_stui_tarball}

# stui drives a standard OpenSSH client at runtime.
Requires:       openssh-clients

%description
stui is a keyboard-driven terminal SSH/SFTP client built on the Charm
ecosystem. It manages hosts and keys from ~/.ssh/config, keeps one
multiplexed OpenSSH ControlMaster connection per instance, offers a
dual-pane SFTP browser and port forwarding, and supports FIDO2/YubiKey
security keys via OpenSSH's ssh-sk-helper.

%prep
# Source0 is a release tarball containing the prebuilt binary under bin/.
mkdir -p %{_builddir}/%{name}-%{version}
tar -xzf "%{_sourcedir}/%{_stui_tarball}" -C %{_builddir}/%{name}-%{version}

%build
# Intentionally empty: the release tarball ships a prebuilt static binary.

%install
install -Dm 0755 \
    %{_builddir}/%{name}-%{version}/bin/stui \
    %{buildroot}%{_bindir}/stui

mkdir -p %{buildroot}%{_datadir}/licenses/%{name}
install -m 0644 \
    %{_builddir}/%{name}-%{version}/LICENSE \
    %{buildroot}%{_datadir}/licenses/%{name}/LICENSE

%files
%license %{_datadir}/licenses/%{name}/LICENSE
%{_bindir}/stui

%changelog