package demo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/go-app-blazar/blazar/blazar"
	"github.com/go-app-blazar/blazar/htmlevent"
	"github.com/go-app-blazar/googleoauthjs"
	"github.com/go-app-blazar/tabler-font"
	"github.com/maxence-charriere/go-app/v11/pkg/app"
	"github.com/tekkamanendless/googlecontactsfeed"
	"github.com/tekkamanendless/httperror"
	"github.com/tekkamanendless/shared-contacts-for-google-workspace/internal/indexeddb"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
	googleoauth2 "google.golang.org/api/oauth2/v2"
	"google.golang.org/api/option"
)

type ContactsPage struct {
	app.Compo

	errorMessage string

	timezone   *time.Location
	authClient *googleoauthjs.TokenClient
	userInfo   *googleoauth2.Userinfo
	userToken  *oauth2.Token

	filter Filter

	ready     bool // This will be true when the initial setup is all ready.
	loggedIn  bool // This will be true when the user is logged in.
	loggingIn bool // This will be true when the user is logging in.

	searching bool
	searched  bool

	contacts         []googlecontactsfeed.GoogleContact
	contactsSyncTime time.Time
	contactsLoading  bool
	contactsLoaded   bool
	filteredContacts []googlecontactsfeed.GoogleContact
}

type Filter struct {
	InternalVersion int    `json:"internalVersion"` // Used to track changes to the schema.
	Search          string `json:"search"`
}

func (c *ContactsPage) OnMount(ctx app.Context) {
	slog.InfoContext(ctx.Context, "ContactsPage: OnMount")

	c.ready = false
	c.loggedIn = false
	c.loggingIn = false

	c.filter = Filter{
		InternalVersion: 1,
	}
	{
		var savedFilter Filter
		ctx.GetState("filter", &savedFilter)
		if savedFilter.InternalVersion != 0 {
			c.filter = savedFilter
		}
	}

	c.timezone = time.Local
	{
		jsTimezone := app.Window().Get("Intl").Call("DateTimeFormat").Call("resolvedOptions").Get("timeZone").String()
		timezone, err := time.LoadLocation(jsTimezone)
		if err != nil {
			slog.ErrorContext(ctx.Context, "ContactsPage: OnMount: could not load timezone", "jsTimezone", jsTimezone, "err", err)
		} else {
			c.timezone = timezone
			slog.InfoContext(ctx.Context, "ContactsPage: OnMount: loaded timezone", "timezone", timezone)
		}
	}
	slog.InfoContext(ctx.Context, "ContactsPage: OnMount: timezone", "timezone", c.timezone)

	c.contacts = []googlecontactsfeed.GoogleContact{}
	c.contactsSyncTime = time.Time{}

	{
		contacts, err := indexeddb.LoadContactsFromIndexedDB(ctx.Context)
		if err != nil {
			slog.ErrorContext(ctx.Context, "ContactsPage: OnMount: error loading contacts from indexedDB.", "err", err)
		} else {
			c.contacts = contacts
			for _, contact := range c.contacts {
				if contact.Updated != nil && contact.Updated.After(c.contactsSyncTime) {
					c.contactsSyncTime = *contact.Updated
				}
			}
			slog.InfoContext(ctx.Context, "ContactsPage: OnMount: loaded contacts from indexedDB.", "contacts", len(c.contacts), "contactsSyncTime", c.contactsSyncTime)
		}
	}

	ctx.Handle("ContactsPage.login", c.login)

	{
		loginCallback := func(token oauth2.Token) {
			slog.InfoContext(ctx.Context, "ContactsPage: OnMount: loginCallback", "token", token)
			c.userToken = &token
			ctx.SetState("user-token", *c.userToken).Persist()

			// NOTE: We're not going to do anything with the token; the rest of the login workflow is handled when needed.
		}

		errorCallback := func(err error) {
			slog.ErrorContext(ctx.Context, "ContactsPage: OnMount: errorCallback.", "err", err)
		}

		c.authClient = googleoauthjs.NewTokenClient(ctx.Context,
			googleoauthjs.WithClientID("531363734726-vvb6f23uehpuk2joljh46uj5igk745qv.apps.googleusercontent.com"),
			googleoauthjs.WithScopes([]string{
				"email",
				"profile",
				"https://www.googleapis.com/auth/admin.reports.audit.readonly",
				"https://www.googleapis.com/auth/contacts.readonly",
				//"https://www.googleapis.com/auth/directory.readonly",
			}),
			googleoauthjs.WithCallback(loginCallback),
			googleoauthjs.WithErrorCallback(errorCallback),
		)
	}

	ctx.Async(func() {
		ctx.GetState("user-token", &c.userToken)
		ctx.GetState("user-info", &c.userInfo)

		if c.userToken != nil && c.userToken.AccessToken != "" {
			slog.InfoContext(ctx.Context, "ContactsPage: OnMount: Saved token found.", "token", c.userToken)

			if c.tokenIsExpired(ctx) {
				slog.InfoContext(ctx.Context, "ContactsPage: OnMount: Token is expired, refreshing token.")

				err := c.refreshToken(ctx)
				if err != nil {
					slog.ErrorContext(ctx.Context, "ContactsPage: OnMount: Could not refresh token.", "err", err)
				} else {
					slog.InfoContext(ctx.Context, "ContactsPage: OnMount: Running initial search.")
					c.refreshContacts(ctx)
					c.search(ctx)
				}
			} else {
				slog.InfoContext(ctx.Context, "ContactsPage: OnMount: Token is not expired, logging in with saved token.")

				err := c.setTokenAsPartOfLoginWorkflow(ctx, *c.userToken)
				if err != nil {
					slog.ErrorContext(ctx.Context, "ContactsPage: OnMount: Could not log in with saved token.", "err", err)
				} else {
					slog.InfoContext(ctx.Context, "ContactsPage: OnMount: Running initial search.")
					c.refreshContacts(ctx)
					c.search(ctx)
				}
			}

			ctx.Update()
		}

		c.ready = true
		slog.InfoContext(ctx.Context, "ContactsPage: OnMount: Ready.")
		ctx.Update()
	})
}

func (c *ContactsPage) OnNav(ctx app.Context) {
	slog.InfoContext(ctx.Context, "ContactsPage: OnNav")
}

func (c *ContactsPage) Render() app.UI {
	slog.InfoContext(context.TODO(), "ContactsPage: Render: ready", "ready", c.ready, "loggingIn", c.loggingIn, "loggedIn", c.loggedIn)

	return blazar.Page().
		Body(
			blazar.Snackbar().
				Observe("snackbar-message"),
			app.IfSlice(!c.ready, func() []app.UI {
				return []app.UI{
					app.Div().Text("Performing initial setup..."),
					blazar.ProgressBar().
						Indeterminate(true),
				}
			}).ElseSlice(func() []app.UI {
				return []app.UI{
					app.IfSlice(c.loggingIn, func() []app.UI {
						return []app.UI{
							app.Div().Text("Logging in with Google..."),
							blazar.ProgressBar().
								Indeterminate(true),
						}
					}).ElseIf(!c.loggedIn, func() app.UI {
						return app.Div().
							Body(
								blazar.Button().
									Label("Sign in with Google").
									Icon(tabler.IconFilledBrandGoogle).
									Disabled(c.loggingIn).
									OnClick(func(ctx app.Context, e htmlevent.MouseEvent) {
										ctx.NewAction("ContactsPage.login")
									}),
							)
					}).ElseSlice(func() []app.UI {
						return []app.UI{
							app.Div().
								Style("display", "flex").
								Style("flex-direction", "row").
								Style("gap", "1em").
								Body(
									app.Div().
										Style("display", "flex").
										Style("flex-direction", "row").
										Style("gap", "1em").
										Style("align-items", "center").
										Body(
											app.Img().
												Src(c.userInfo.Picture).
												Width(32).
												Height(32).
												Style("border-radius", "50%").
												Attr("referrerpolicy", "no-referrer"),
											app.Div().
												Body(
													app.Div().
														Text(c.userInfo.Name),
													app.Div().
														Style("font-size", "0.8em").
														Text(c.userInfo.Email),
												),
										),
									app.Div().
										Style("flex", "1"),
									app.Div().
										Body(
											blazar.Button().
												Label("Log out").
												Icon(tabler.IconOutlineLogout).
												OnClick(func(ctx app.Context, e htmlevent.MouseEvent) {
													c.logout(ctx)
													ctx.Update()
												}),
										),
								),
							app.Div().
								Body(
									blazar.Form().
										Body().
										Action(
											blazar.FormAction{
												Name: "Reload Contacts",
												Icon: tabler.IconOutlineDownload,
												Function: func(ctx app.Context) {
													c.loadContacts(ctx)
													c.search(ctx)
												},
											},
											blazar.FormAction{
												Name: "Refresh Contacts",
												Icon: tabler.IconOutlineRefresh,
												Function: func(ctx app.Context) {
													c.refreshContacts(ctx)
													c.search(ctx)
												},
											},
										),
									blazar.ProgressBar().
										Style("visibility", func() string {
											if c.searching {
												return "visible"
											}
											return "hidden"
										}()).
										Indeterminate(true),
								),
							app.If(c.errorMessage != "", func() app.UI {
								return blazar.StatusBar().
									Bad().
									Text(c.errorMessage)
							}),
							app.If(c.contactsLoaded, func() app.UI {
								return app.Div().
									Style("font-size", "0.8em").
									Style("gap", "1em").
									Style("display", "flex").
									Style("flex-direction", "column").
									Body(
										app.H2().Text("Contacts Table"),
										c.renderContactsFilter(),
										c.renderContactsTable(),
									)
							}),
						}
					}),
				}
			}),
		)
}

func (c *ContactsPage) renderContactsFilter() app.UI {
	return blazar.Card().
		Body(
			blazar.Form().
				Body(
					blazar.Input[string]().
						Label("Search").
						Placeholder("Search for a contact").
						Bind(&c.filter.Search),
				).
				Action(blazar.FormAction{
					Name:     "Search",
					Icon:     tabler.IconOutlineSearch,
					Function: c.search,
				}),
		)
}

func (c *ContactsPage) renderContactsTable() app.UI {
	return blazar.Table[googlecontactsfeed.GoogleContact]().
		Columns([]blazar.TableColumn[googlecontactsfeed.GoogleContact]{
			{
				Name: "Title",
				Value: func(row googlecontactsfeed.GoogleContact) any {
					return row.Title
				},
			},
			{
				Name: "Email Address",
				Value: func(row googlecontactsfeed.GoogleContact) any {
					emailAddresses := []string{}
					for _, emailAddress := range row.GDEmails {
						emailAddresses = append(emailAddresses, emailAddress.Address)
					}
					return strings.Join(emailAddresses, ", ")
				},
			},
			{
				Name: "Phone Number",
				Value: func(row googlecontactsfeed.GoogleContact) any {
					phoneNumbers := []string{}
					for _, phoneNumber := range row.GDPhoneNumbers {
						phoneNumbers = append(phoneNumbers, formatPhoneNumber(phoneNumber.Value))
					}
					return strings.Join(phoneNumbers, ", ")
				},
			},
		}).
		Rows(c.filteredContacts).
		PageSize(20)
}

func formatPhoneNumber(phoneNumber string) string {
	if phoneNumber == "" {
		return ""
	}
	phoneNumber = strings.ReplaceAll(phoneNumber, " ", "")
	phoneNumber = strings.ReplaceAll(phoneNumber, "-", "")
	phoneNumber = strings.ReplaceAll(phoneNumber, "(", "")
	phoneNumber = strings.ReplaceAll(phoneNumber, ")", "")
	phoneNumber = strings.ReplaceAll(phoneNumber, ".", "")
	if strings.HasPrefix(phoneNumber, "+1") {
		localPortion := phoneNumber[2:]
		if len(localPortion) == 10 {
			return "(" + localPortion[:3] + ") " + localPortion[3:6] + "-" + localPortion[6:]
		}
	}
	return phoneNumber
}

func (c *ContactsPage) login(ctx app.Context, action app.Action) {
	ctx.Dispatch(func(ctx app.Context) {
		c.loggingIn = true
	})

	ctx.Async(func() {
		err := func() error {
			slog.InfoContext(ctx.Context, "ContactsPage: login.")

			c.loggingIn = true
			slog.InfoContext(ctx.Context, "ContactsPage: login: Started.", "loggingIn", c.loggingIn, "loggedIn", c.loggedIn)

			defer func() {
				c.loggingIn = false

				slog.InfoContext(ctx.Context, "ContactsPage: login: Complete.", "loggingIn", c.loggingIn, "loggedIn", c.loggedIn)

				ctx.Update()
			}()

			if c.authClient == nil {
				slog.ErrorContext(ctx.Context, "ContactsPage: login: authClient is nil")
				return fmt.Errorf("authClient is nil")
			}

			err := c.authClient.RequestAccessToken()
			if err != nil {
				slog.ErrorContext(ctx.Context, "ContactsPage: login: error requesting access token.", "err", err)
				return fmt.Errorf("failed to refresh token: %w", err)
			}

			err = c.setTokenAsPartOfLoginWorkflow(ctx, c.authClient.Token())
			if err != nil {
				slog.ErrorContext(ctx.Context, "ContactsPage: login: error logging in with token.", "err", err)
				return fmt.Errorf("failed to login with token: %w", err)
			}

			ctx.Defer(func(ctx app.Context) {
				slog.InfoContext(ctx.Context, "ContactsPage: login: Running search after Google login.")
				c.refreshContacts(ctx)
				c.search(ctx)
			})

			return nil
		}()
		if err != nil {
			slog.ErrorContext(ctx.Context, "ContactsPage: login: Render: could not login.", "err", err)
			blazar.SendSnackbarMessage(ctx, "snackbar-message", blazar.SnackbarMessage().Closable(true).Bad().Text("Could not sign in with Google: "+err.Error()))
			return
		}
	})
}

func (c *ContactsPage) setTokenAsPartOfLoginWorkflow(ctx app.Context, token oauth2.Token) error {
	defer func() {
		c.loggedIn = true
		slog.InfoContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: Complete.", "loggingIn", c.loggingIn, "loggedIn", c.loggedIn)

		ctx.Update()
	}()

	tokenSource := oauth2.StaticTokenSource(&token)
	slog.InfoContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: tokenSource.", "tokenSource", tokenSource)

	googleOauthClient, err := googleoauth2.NewService(ctx, option.WithTokenSource(tokenSource))
	if err != nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: error creating google oauth client.", "err", err)
		return fmt.Errorf("failed to create google oauth client: %w", err)
	}

	slog.InfoContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: googleOauthClient created.", "googleOauthClient", googleOauthClient)
	userInfo, err := googleOauthClient.Userinfo.Get().Do()
	if err != nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: could not get user info.", "err", err)

		if retrieveErr, ok := errors.AsType[*googleapi.Error](err); ok {
			slog.ErrorContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: oauth2 error.", "Code", retrieveErr.Code)
			if retrieveErr.Code == 401 {
				c.logout(ctx)
			}
		}

		return fmt.Errorf("failed to get user info: %w", err)
	}
	slog.InfoContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: userInfo retrieved.", "userInfo", userInfo)
	c.userInfo = userInfo
	ctx.SetState("user-info", c.userInfo).Persist()

	slog.InfoContext(ctx.Context, "ContactsPage: setTokenAsPartOfLoginWorkflow: Sending snackbar message.", "Email", c.userInfo.Email)
	blazar.SendSnackbarMessage(ctx, "snackbar-message", blazar.SnackbarMessage().Closable(true).Text("You are logged in as "+c.userInfo.Email))

	// TODO: Call History for Google Voice used to load (update) the contacts here.

	return nil
}

func (c *ContactsPage) loadContacts(ctx app.Context) error {
	c.contacts = []googlecontactsfeed.GoogleContact{}
	c.contactsSyncTime = time.Time{}

	return c.refreshContacts(ctx)
}

func (c *ContactsPage) refreshContacts(ctx app.Context) error {
	c.contactsLoading = true

	defer func() {
		c.contactsLoading = false

		ctx.Update()
	}()

	domain := ""
	if i := strings.Index(c.userInfo.Email, "@"); i > 0 {
		domain = c.userInfo.Email[i+1:]
	}
	contactsClient := googlecontactsfeed.NewClient(
		googlecontactsfeed.WithDomain(domain),
		googlecontactsfeed.WithAccessToken(c.userToken.AccessToken),
	)

	getContactsOptions := googlecontactsfeed.GetContactsOptions{
		MaxResults: 100_000,
	}
	if !c.contactsSyncTime.IsZero() {
		getContactsOptions.UpdatedMin = googlecontactsfeed.QueryTimestamp(c.contactsSyncTime.Add(1 * time.Second))
		slog.InfoContext(ctx.Context, "ContactsPage: refreshContacts: getContactsOptions.UpdatedMin", "updatedMin", getContactsOptions.UpdatedMin)
	}
	contacts, err := contactsClient.GetContacts(ctx, getContactsOptions)
	if err != nil {
		if errors.Is(err, httperror.ErrStatusForbidden) {
			// The user does not have access to the legacy shared contacts API.
			slog.InfoContext(ctx.Context, "ContactsPage: refreshContacts: user does not have access to the legacy shared contacts API.", "err", err)
			c.errorMessage = err.Error()

			// Continue with zero contacts.
			contacts = []googlecontactsfeed.GoogleContact{}
		} else {
			slog.ErrorContext(ctx.Context, "ContactsPage: refreshContacts: could not get contacts.", "err", err)

			blazar.SendSnackbarMessage(ctx, "snackbar-message", blazar.SnackbarMessage().Closable(true).Bad().Text("Could not get contacts: "+err.Error()))

			return fmt.Errorf("failed to get contacts: %w", err)
		}
	}

	var lastUpdatedTime time.Time
	deletedContacts := 0
	updatedContacts := 0
	newContacts := 0
	for _, contact := range contacts {
		if contact.Updated != nil {
			if lastUpdatedTime.IsZero() || lastUpdatedTime.Before(*contact.Updated) {
				lastUpdatedTime = *contact.Updated
			}
		}

		if contact.Deleted {
			c.contacts = slices.DeleteFunc(c.contacts, func(c googlecontactsfeed.GoogleContact) bool {
				return c.ID == contact.ID
			})
			deletedContacts++
			continue
		}

		if c.contactsSyncTime.IsZero() {
			c.contacts = append(c.contacts, contact)
		} else {
			i := slices.IndexFunc(c.contacts, func(c googlecontactsfeed.GoogleContact) bool {
				return c.ID == contact.ID
			})
			if i < 0 {
				c.contacts = append(c.contacts, contact)
				newContacts++
				slog.InfoContext(ctx.Context, "ContactsPage: refreshContacts: New contact.", "contact", contact)
			} else {
				c.contacts[i] = contact
				updatedContacts++
			}
		}
	}
	slog.InfoContext(ctx.Context, "ContactsPage: refreshContacts: Got the contacts.", "contacts", len(contacts), "lastUpdatedTime", lastUpdatedTime, "deletedContacts", deletedContacts, "updatedContacts", updatedContacts, "newContacts", newContacts)

	slices.SortFunc(c.contacts, func(a, b googlecontactsfeed.GoogleContact) int {
		diff := strings.Compare(a.Title, b.Title)
		if diff != 0 {
			return diff
		}
		emailsA := []string{}
		for _, email := range a.GDEmails {
			emailsA = append(emailsA, email.Address)
		}
		emailsB := []string{}
		for _, email := range b.GDEmails {
			emailsB = append(emailsB, email.Address)
		}
		diff = strings.Compare(strings.Join(emailsA, ","), strings.Join(emailsB, ","))
		if diff != 0 {
			return diff
		}
		phoneNumbersA := []string{}
		for _, phoneNumber := range a.GDPhoneNumbers {
			phoneNumbersA = append(phoneNumbersA, phoneNumber.Value)
		}
		phoneNumbersB := []string{}
		for _, phoneNumber := range b.GDPhoneNumbers {
			phoneNumbersB = append(phoneNumbersB, phoneNumber.Value)
		}
		if diff != 0 {
			return diff
		}
		return strings.Compare(a.ID, b.ID)
	})
	c.contactsSyncTime = lastUpdatedTime
	slog.InfoContext(ctx.Context, "ContactsPage: refreshContacts: Got the contacts.", "contacts", len(contacts), "lastUpdatedTime", lastUpdatedTime)

	err = indexeddb.SaveContactsToIndexedDB(ctx.Context, c.contacts)
	if err != nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: refreshContacts: error saving contacts to indexedDB.", "err", err)
	}

	c.contactsLoaded = true

	slog.InfoContext(ctx.Context, "ContactsPage: refreshContacts: contacts synced.")
	return nil
}

// tokenIsExpired returns true if the token is expired.
func (c *ContactsPage) tokenIsExpired(ctx app.Context) bool {
	if c.userToken == nil {
		return true
	}
	if c.userToken.AccessToken != "" {
		if c.userToken.Expiry.Before(time.Now()) {
			return true
		}
	}

	tokenInfo, err := c.authClient.TokenInfo(ctx.Context, c.userToken.AccessToken)
	if err != nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: tokenIsExpired: error", "err", err)
		return true
	}

	if tokenInfo.ExpiresIn < 300*time.Second {
		return true
	}

	return false
}

func (c *ContactsPage) refreshToken(ctx app.Context) error {
	slog.InfoContext(ctx.Context, "ContactsPage: refreshToken")
	if c.authClient == nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: refreshToken: authClient is nil")
		return fmt.Errorf("authClient is nil")
	}
	if c.userInfo == nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: refreshToken: userInfo is nil")
		return fmt.Errorf("userInfo is nil")
	}

	err := c.authClient.RequestAccessToken(
		googleoauthjs.WithOverridablePrompt(googleoauthjs.PromptEmptyString),
		googleoauthjs.WithOverridableLoginHint(c.userInfo.Id),
	)
	if err != nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: refreshToken: error", "err", err)
		return fmt.Errorf("failed to refresh token: %w", err)
	}

	err = c.setTokenAsPartOfLoginWorkflow(ctx, c.authClient.Token())
	if err != nil {
		slog.ErrorContext(ctx.Context, "ContactsPage: refreshToken: error", "err", err)
		return fmt.Errorf("failed to login with token: %w", err)
	}

	return nil
}

func (c *ContactsPage) logout(ctx app.Context) {
	slog.InfoContext(ctx.Context, "ContactsPage: logout")
	c.userInfo = nil
	ctx.SetState("user-info", nil).Persist()

	c.userToken = nil
	ctx.SetState("user-token", nil).Persist()

	c.contacts = []googlecontactsfeed.GoogleContact{}

	c.loggedIn = false
	c.loggingIn = false

	blazar.SendSnackbarMessage(ctx, "snackbar-message", blazar.SnackbarMessage().Closable(true).Text("You have been logged out."))
}

func (c *ContactsPage) search(ctx app.Context) {
	slog.InfoContext(ctx.Context, "ContactsPage: search")

	c.searching = true

	searchString := strings.ToLower(c.filter.Search)

	c.filteredContacts = []googlecontactsfeed.GoogleContact{}
	for _, contact := range c.contacts {
		match := false
		if strings.Contains(strings.ToLower(contact.Title), searchString) {
			match = true
		}
		for _, email := range contact.GDEmails {
			if strings.Contains(strings.ToLower(email.Address), searchString) {
				match = true
				break
			}
		}
		for _, phoneNumber := range contact.GDPhoneNumbers {
			if strings.Contains(formatPhoneNumber(phoneNumber.Value), searchString) {
				match = true
				break
			}
		}
		if match {
			c.filteredContacts = append(c.filteredContacts, contact)
		}
	}

	c.searching = false
	ctx.Update()
}

/* TODO: PUT CONTACT
ctx.Async(func() {
	if c.tokenIsExpired(ctx) {
		slog.InfoContext(ctx.Context, "ContactsPage: search: token is expired")
		err := c.refreshToken(ctx)
		if err != nil {
			slog.ErrorContext(ctx.Context, "ContactsPage: search: error", "err", err)
			ctx.Dispatch(func(ctx app.Context) {
				c.searching = false
			})
			blazar.SendSnackbarMessage(ctx, "snackbar-message", blazar.SnackbarMessage().Closable(true).Bad().Text("Error searching: "+err.Error()))
			return
		}
	}

	// TODO: Load the contacts from the API.

	ctx.Dispatch(func(ctx app.Context) {
		c.searching = false
		c.searched = true
	})
})
*/
