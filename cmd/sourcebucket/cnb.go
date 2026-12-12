package main

import (
	"context"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

func (b settingsBridge) CNB(ctx context.Context) (domain.CNBConfig, error) {
	actor, err := b.actor(ctx)
	if err != nil {
		return domain.CNBConfig{}, err
	}
	value := ctx.Value(settingsSessionKey{}).(settingsSession)
	if err := b.service.Authorize(ctx, actor, security.ActionSettingsManage, "", value.ip); err != nil {
		return domain.CNBConfig{}, serviceError(err)
	}
	cnb, err := b.service.CNBCredentials(ctx)
	return cnb, serviceError(err)
}

func (b settingsBridge) SaveCNB(ctx context.Context, value domain.CNBConfig) error {
	actor, err := b.actor(ctx)
	if err != nil {
		return err
	}
	return serviceError(b.service.SetCNB(ctx, actor, value))
}
