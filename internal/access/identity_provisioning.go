package access

// SyncProvisionedUser 在外部身份、用户与默认角色一起提交后刷新该用户的授权。
func (s *Service) SyncProvisionedUser(userID string) error {
	return s.syncPolicyAffecting("identity_user_create", []string{userID})
}
