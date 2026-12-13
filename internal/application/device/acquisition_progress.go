package device

func acquisitionWorkerCompletedEvent(group *acquisitionGroup, result acquisitionGroupResult, fatal error) PreparationEvent {
	leader := group.items[0]
	event := PreparationEvent{
		Stage:   PreparationAcquisitionWorkerCompleted,
		Episode: leader.episode,
		Action:  leader.action,
	}
	if fatal != nil {
		event.Err = fatal
		return event
	}
	for _, item := range group.items {
		if outcome, exists := result.outcomes[item]; exists && outcome.err != nil {
			event.Err = outcome.err
			break
		}
	}
	return event
}

func warn(warning WarningFunc, message string) {
	if warning != nil {
		warning(message)
	}
}
