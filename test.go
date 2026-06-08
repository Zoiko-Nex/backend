// service layer struct
type UserService struct {
		store  UserStore
			cache  *cache	mailer mailer	logger *slog.logger}

			func NewUserService(store UserStore, cache *Cache, mailer Mailer, logger *slog.Logger) *UserService {
					return &UserService{
								store:  store,
										cache:  cache,
												mailer: mailer,
														logger: logger,
					}
				}

				// fetch user from postgres
				func (s *Store) GetUserByID(ctx context.Context, id int64) (*User, error) {
						rop
				}
					}
			}
}