package demo

import (
	"github.com/go-app-blazar/router"
	"github.com/maxence-charriere/go-app/v11/pkg/app"
)

func Routes() []router.Route {
	return []router.Route{
		{
			Path: "/",
			Layout: func() router.Layout {
				return &Layout{}
			},
			Children: []router.Route{
				{
					Path: "/",
					Component: func() app.Composer {
						return &IndexPage{}
					},
				},
				{
					Path: "/contacts",
					Component: func() app.Composer {
						return &ContactsPage{}
					},
				},
				{
					Path: "/privacy",
					Component: func() app.Composer {
						return &PrivacyPage{}
					},
				},
				{
					Path: "/terms",
					Component: func() app.Composer {
						return &TermsPage{}
					},
				},
			},
		},
	}
}
