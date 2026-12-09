package sshd

// Ciphers maps the wodSSHServer SSHCiphers enumeration to x/crypto/ssh
// cipher names. A nil list means "any" (library defaults). supported is
// false for values x/crypto/ssh cannot provide (DES, Blowfish, CAST128,
// unknown), which also fall back to "any".
func Ciphers(v int) (list []string, supported bool) {
	switch v {
	case 0:
		return nil, true
	case 2:
		return []string{"3des-cbc"}, true
	case 3:
		return []string{"aes128-ctr", "aes192-ctr", "aes256-ctr", "aes128-gcm@openssh.com", "aes256-gcm@openssh.com"}, true
	case 5:
		return []string{"aes128-ctr", "aes128-gcm@openssh.com"}, true
	case 6:
		return []string{"aes192-ctr"}, true
	case 7:
		return []string{"aes256-ctr", "aes256-gcm@openssh.com"}, true
	default:
		return nil, false
	}
}
