package handler

import "haruki-cloud/internal/commandregistry"

const DefaultPriority = commandregistry.DefaultPriority

type CommandHandler interface {
	commandregistry.CommandHandler
	Handle(Context) (*CommandRequest, error)
}

type CommandHandlerBase = commandregistry.CommandHandlerBase
