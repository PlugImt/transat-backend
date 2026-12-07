import type { PanelAccess } from "./access";
import type {
  AdminItem,
  AdminQueuedEntry,
  AdminWaitlist,
  CancelReservationRequest,
  CancelReservationResult,
  ItemStatus,
  ReservationFilters,
  ReservationPage,
  ReservationStats,
} from "./reservationTypes";
import type {
  ActiveUsersPeriod,
  ActiveUsersPoint,
  ActivityHeatmapRange,
  ActivityHourPoint,
  ApproveAllResult,
  AppUsageStats,
  AppVersionStat,
  BassineScore,
  BassineScoreHistory,
  Club,
  DashboardStats,
  EndpointApiStat,
  Event,
  GlobalApiStats,
  MenuItem,
  MenuItemReview,
  NotificationRecipients,
  PhotoAlbum,
  PhotoAlbumsFilter,
  PhotoAlbumsPage,
  PhotoboothAlbumCount,
  PhotoboothAlbumFolder,
  PhotoboothApproveResult,
  PhotoboothEvent,
  PhotoboothEventFrame,
  PhotoboothEventSettings,
  PhotoboothLayoutCatalog,
  PhotoboothPendingFolder,
  PhotoboothPendingPicture,
  PhotoboothStats,
  PhotoReport,
  PhotoReportReason,
  PhotoReportsFilter,
  PhotoReportsPage,
  PushMessageSummary,
  SendNotificationRequest,
  TraqArticle,
  TraqType,
  UpdateBassineScoreRequest,
  User,
} from "./types";

const API_BASE_URL = process.env.NEXT_PUBLIC_API_URL || "http://localhost:3001";

// API response shapes are validated by their existing consumers, not this transport layer.
// biome-ignore lint/suspicious/noExplicitAny: Preserve the current unvalidated JSON boundary.
type UncheckedJson = any;
type ApiResponse<T = UncheckedJson> = { data: T };
type RequestConfig = { params?: Record<string, string | number | undefined> };

const request = async <T = UncheckedJson>(
  method: string,
  path: string,
  body?: unknown,
  config: RequestConfig = {},
  headers: Record<string, string> = {},
): Promise<ApiResponse<T>> => {
  const url = new URL(path.replace(/^\/+/, ""), `${API_BASE_URL.replace(/\/+$/, "")}/`);
  for (const [key, value] of Object.entries(config.params ?? {})) {
    if (value !== undefined) url.searchParams.set(key, String(value));
  }

  const token = typeof window !== "undefined" ? localStorage.getItem("adminToken") : null;
  const requestHeaders: Record<string, string> = {
    Accept: "application/json",
    ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
    ...(token ? { Authorization: `Bearer ${token}` } : {}),
    ...headers,
  };

  let response: Response;
  try {
    response = await fetch(url, {
      method,
      headers: requestHeaders,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch (cause) {
    throw new Error("Network request failed", { cause });
  }

  const text = await response.text();
  let data: unknown;
  try {
    data = text ? JSON.parse(text) : undefined;
  } catch {
    data = text;
  }

  if (!response.ok) {
    const serverMessage =
      data && typeof data === "object" && "error" in data
        ? String(data.error)
        : `Request failed with status ${response.status}`;
    const error = new Error(serverMessage) as Error & {
      response: { status: number; data: unknown };
    };
    error.response = { status: response.status, data };
    throw error;
  }

  return { data: data as T };
};

const api = {
  get: <T = UncheckedJson>(path: string, config?: RequestConfig) =>
    request<T>("GET", path, undefined, config),
  post: <T = UncheckedJson>(path: string, body?: unknown) => request<T>("POST", path, body),
  put: <T = UncheckedJson>(path: string, body?: unknown) => request<T>("PUT", path, body),
  patch: <T = UncheckedJson>(path: string, body?: unknown) => request<T>("PATCH", path, body),
  delete: <T = UncheckedJson>(path: string, config?: { data?: unknown }) =>
    request<T>("DELETE", path, config?.data),
};

function asArray<T>(data: T[] | null | undefined): T[] {
  return data ?? [];
}

export const authApi = {
  login: async (email: string, password: string) => {
    const response = await api.post("/auth/login", { email, password });
    return response.data;
  },
  /** What this account may open in the panel: everything for administrators, a few sections for some roles. */
  access: async (token: string): Promise<PanelAccess> => {
    const response = await request<PanelAccess>("GET", "/admin/access", undefined, undefined, {
      Authorization: `Bearer ${token}`,
    });
    return response.data;
  },
  verify: async (token: string) => {
    const response = await request("GET", "/newf/me", undefined, undefined, {
      Authorization: `Bearer ${token}`,
    });
    return response.data;
  },
};

export const usersApi = {
  getAll: async (): Promise<User[]> => {
    const response = await api.get("/admin/users");
    return asArray<User>(response.data);
  },
  create: async (user: Partial<User>) => {
    const filteredUser = Object.fromEntries(
      Object.entries(user).filter(
        ([, value]) => value !== "" && value !== null && value !== undefined,
      ),
    );
    const response = await api.post("/admin/users", filteredUser);
    return response.data;
  },
  update: async (email: string, user: Partial<User>) => {
    try {
      const response = await api.patch(`/admin/users/${encodeURIComponent(email)}`, user);
      return response.data;
    } catch (error: unknown) {
      console.error("Error updating user:", error);
      throw error;
    }
  },
  updateRoles: async (email: string, roles: string[]) => {
    const response = await api.patch(`/admin/users/${encodeURIComponent(email)}/roles`, { roles });
    return response.data;
  },
  deleteUser: async (email: string) => {
    const response = await api.delete(`/admin/users/${encodeURIComponent(email)}`);
    return response.data;
  },
  validateUser: async (email: string) => {
    const response = await api.post(`/admin/users/${encodeURIComponent(email)}/validate`);
    return response.data;
  },
};

export const eventsApi = {
  getAll: async (): Promise<Event[]> => {
    const response = await api.get("/admin/events");
    return asArray<Event>(response.data).sort(
      (a, b) => new Date(a.start_date).getTime() - new Date(b.start_date).getTime(),
    );
  },
  create: async (event: Partial<Event>) => {
    const filteredEvent = Object.fromEntries(
      Object.entries(event).filter(
        ([, value]) => value !== "" && value !== null && value !== undefined,
      ),
    );
    const response = await api.post("/admin/events", filteredEvent);
    return response.data;
  },
  update: async (id: number, event: Partial<Event>) => {
    const response = await api.patch(`/admin/events/${id}`, event);
    return response.data;
  },
  delete: async (id: number) => {
    const response = await api.delete(`/admin/events/${id}`);
    return response.data;
  },
};

export const clubsApi = {
  getAll: async (): Promise<Club[]> => {
    const response = await api.get("/admin/clubs");
    return asArray<Club>(response.data);
  },
  getOwners: async (id: number): Promise<User[]> => {
    const response = await api.get(`/club/${id}`);
    const data = response.data;
    if (Array.isArray(data.responsibles)) {
      return data.responsibles;
    }
    if (data.responsible) {
      return [data.responsible];
    }
    return [];
  },
  create: async (club: Partial<Club>) => {
    const filteredClub = Object.fromEntries(
      Object.entries(club).filter(
        ([, value]) => value !== "" && value !== null && value !== undefined,
      ),
    );
    const response = await api.post("/admin/clubs", filteredClub);
    return response.data;
  },
  update: async (id: number, club: Partial<Club>) => {
    const response = await api.patch(`/admin/clubs/${id}`, club);
    return response.data;
  },
  delete: async (id: number) => {
    const response = await api.delete(`/admin/clubs/${id}`);
    return response.data;
  },
  addOwner: async (clubId: number, email: string) => {
    const response = await api.post(`/club/${clubId}/respo`, { email });
    return response.data;
  },
  removeOwner: async (clubId: number, email: string) => {
    const response = await api.delete(`/club/${clubId}/respo`, {
      data: { email },
    });
    return response.data;
  },
};

export const statsApi = {
  getDashboard: async (): Promise<DashboardStats> => {
    const response = await api.get("/statistics/dashboard");
    return response.data;
  },
  getGlobal: async (): Promise<GlobalApiStats | null> => {
    const response = await api.get("/statistics/global");
    return response.data?.statistics ?? null;
  },
  getEndpoints: async (): Promise<EndpointApiStat[]> => {
    const response = await api.get("/statistics/endpoints");
    return asArray<EndpointApiStat>(response.data?.statistics);
  },
  getActiveUsers: async (period: ActiveUsersPeriod): Promise<ActiveUsersPoint[]> => {
    const response = await api.get("/statistics/active-users", { params: { period } });
    return asArray<ActiveUsersPoint>(response.data?.data);
  },
  getActivityHeatmap: async (range: ActivityHeatmapRange): Promise<ActivityHourPoint[]> => {
    const response = await api.get("/statistics/activity-heatmap", { params: { range } });
    return asArray<ActivityHourPoint>(response.data?.data);
  },
  getAppUsage: async (): Promise<AppUsageStats> => {
    const response = await api.get("/statistics/app");
    return response.data;
  },
};

export const rolesApi = {
  getAll: async (): Promise<{ id_roles: number; name: string }[]> => {
    const response = await api.get("/admin/roles");
    return asArray<{ id_roles: number; name: string }>(response.data);
  },
};

export const notificationsApi = {
  send: async (request: SendNotificationRequest): Promise<NotificationRecipients> => {
    const response = await api.post("/admin/notifications/send", request);
    return response.data;
  },
  appVersions: async (): Promise<AppVersionStat[]> => {
    const response = await api.get("/admin/notifications/app-versions");
    return asArray<AppVersionStat>(response.data?.versions);
  },
  /** Stores an image on Transat's public storage and returns its https address. */
  uploadImage: async (file: File): Promise<string> => {
    const form = new FormData();
    form.append("file", file);
    const token = localStorage.getItem("adminToken");
    const response = await fetch(new URL("upload", `${API_BASE_URL.replace(/\/+$/, "")}/`), {
      method: "POST",
      headers: token ? { Authorization: `Bearer ${token}` } : {},
      body: form,
    });
    const data = await response.json().catch(() => ({}));
    if (!response.ok || typeof data?.url !== "string") {
      throw new Error(data?.error ?? "Échec de l'envoi de l'image");
    }
    return data.url;
  },
  recent: async (limit = 8): Promise<PushMessageSummary[]> => {
    const response = await api.get("/admin/notifications/messages", { params: { limit } });
    return asArray<PushMessageSummary>(response.data?.messages);
  },
  message: async (id: number): Promise<PushMessageSummary> => {
    const response = await api.get(`/admin/notifications/messages/${id}`);
    return response.data;
  },
};

export const menuApi = {
  getAll: async (): Promise<MenuItem[]> => {
    const response = await api.get("/admin/menu");
    return asArray<MenuItem>(response.data);
  },
  delete: async (id: number) => {
    const response = await api.delete(`/admin/menu/${id}`);
    return response.data;
  },
  getReviews: async (id: number): Promise<MenuItemReview[]> => {
    const response = await api.get(`/admin/menu/${id}/reviews`);
    return asArray<MenuItemReview>(response.data);
  },
  deleteReview: async (id: number, email: string) => {
    const response = await api.delete(`/admin/menu/${id}/reviews/${encodeURIComponent(email)}`);
    return response.data;
  },
};

export const reviewsApi = {
  getAll: async (userEmail?: string): Promise<MenuItemReview[]> => {
    const params = userEmail ? `?user_email=${encodeURIComponent(userEmail)}` : "";
    const response = await api.get(`/admin/reviews${params}`);
    return asArray<MenuItemReview>(response.data);
  },
};

export const bassineApi = {
  getScores: async (): Promise<BassineScore[]> => {
    const response = await api.get("/admin/bassine/scores");
    return asArray<BassineScore>(response.data);
  },
  updateScore: async (request: UpdateBassineScoreRequest) => {
    const response = await api.post("/admin/bassine/update-score", request);
    return response.data;
  },
  getHistory: async (email: string): Promise<BassineScoreHistory[]> => {
    const response = await api.get(`/admin/bassine/history/${encodeURIComponent(email)}`);
    return asArray<BassineScoreHistory>(response.data);
  },
};

export interface ReservationItem {
  id: number;
  name: string;
  slot: boolean;
  description?: string;
  location?: string;
  warning_message?: string;
  confirmation_message?: string;
}

export interface UpdateReservationItemMessagesRequest {
  warning_message?: string | null;
  confirmation_message?: string | null;
}

export interface ReservationCategory {
  type: "category";
  id: number;
  name: string;
  club_id: number;
  club_name: string;
  parent_id?: number;
  children?: ReservationCategory[];
  items: ReservationItem[];
}

export interface ReservationTreeItem {
  type: "category" | "club_items";
  id?: number;
  name?: string;
  club_id?: number;
  club_name?: string;
  parent_id?: number;
  /** Hidden from the app, with everything inside it. */
  hidden?: boolean;
  /** An enclosing category is hidden, which hides this one too. */
  hidden_by_parent?: boolean;
  children?: ReservationTreeItem[];
  items?: ReservationItem[];
}

export interface CreateCategoryRequest {
  name: string;
  id_club_parent?: number;
  id_category_parent?: number;
}

export interface UpdateCategoryRequest {
  name?: string;
  hidden?: boolean;
}

export interface CreateItemRequest {
  name: string;
  slot: boolean;
  description?: string;
  location?: string;
  id_club_parent?: number;
  id_category_parent?: number;
  status?: ItemStatus;
}

export interface UpdateItemRequest {
  name?: string;
  slot?: boolean;
  description?: string | null;
  location?: string | null;
  warning_message?: string | null;
  confirmation_message?: string | null;
  status?: ItemStatus;
  status_note?: string | null;
}

export const traqApi = {
  getAllArticles: async (): Promise<TraqArticle[]> => {
    const response = await api.get("/traq/");
    return asArray<TraqArticle>(response.data);
  },
  createArticle: async (article: Partial<TraqArticle>) => {
    const response = await api.post("/traq/", article);
    return response.data;
  },
  updateArticle: async (id: number, article: Partial<TraqArticle>) => {
    const response = await api.patch(`/traq/${id}`, article);
    return response.data;
  },
  deleteArticle: async (id: number) => {
    const response = await api.delete(`/traq/${id}`);
    return response.data;
  },
  getAllTypes: async (): Promise<TraqType[]> => {
    const response = await api.get("/traq/types/");
    return asArray<TraqType>(response.data);
  },
  createType: async (type: { name: string }) => {
    const response = await api.post("/traq/types/", type);
    return response.data;
  },
  updateType: async (id: number, type: { name: string }) => {
    const response = await api.patch(`/traq/types/${id}`, type);
    return response.data;
  },
  deleteType: async (id: number) => {
    const response = await api.delete(`/traq/types/${id}`);
    return response.data;
  },
};

export const reservationApi = {
  getItemsForClub: async (clubId: number): Promise<ReservationItem[]> => {
    const response = await api.get(`/admin/clubs/${clubId}/reservation-items`);
    return asArray<ReservationItem>(response.data);
  },
  updateItemMessages: async (itemId: number, messages: UpdateReservationItemMessagesRequest) => {
    const response = await api.patch(`/admin/reservation-items/${itemId}/messages`, messages);
    return response.data;
  },
  getTree: async (): Promise<ReservationTreeItem[]> => {
    const response = await api.get("/admin/reservations/tree");
    return asArray<ReservationTreeItem>(response.data);
  },
  createCategory: async (category: CreateCategoryRequest) => {
    const response = await api.post("/admin/reservations/categories", category);
    return response.data;
  },
  updateCategory: async (id: number, category: UpdateCategoryRequest) => {
    const response = await api.patch(`/admin/reservations/categories/${id}`, category);
    return response.data;
  },
  deleteCategory: async (id: number) => {
    const response = await api.delete(`/admin/reservations/categories/${id}`);
    return response.data;
  },
  createItem: async (item: CreateItemRequest) => {
    const response = await api.post("/admin/reservations/items", item);
    return response.data;
  },
  updateItem: async (id: number, item: UpdateItemRequest) => {
    const response = await api.patch(`/admin/reservations/items/${id}`, item);
    return response.data;
  },
  deleteItem: async (id: number) => {
    const response = await api.delete(`/admin/reservations/items/${id}`);
    return response.data;
  },
  getCatalogue: async (): Promise<AdminItem[]> => {
    const response = await api.get("/admin/reservations/items");
    return asArray<AdminItem>(response.data);
  },
  getStats: async (): Promise<ReservationStats> => {
    const response = await api.get("/admin/reservations/stats");
    return response.data;
  },
  list: async (filters: ReservationFilters): Promise<ReservationPage> => {
    const response = await api.get("/admin/reservations", {
      params: {
        status: filters.status || undefined,
        kind: filters.kind || undefined,
        item_id: filters.item_id,
        q: filters.q || undefined,
        from: filters.from,
        to: filters.to,
        overdue_days: filters.overdue_days,
        order: filters.order,
        limit: filters.limit,
        offset: filters.offset,
      },
    });
    return response.data;
  },
  cancel: async (request: CancelReservationRequest): Promise<CancelReservationResult> => {
    const response = await api.post("/admin/reservations/cancel", request);
    return response.data;
  },
  markReturned: async (
    itemId: number,
  ): Promise<{ owner: string; waitlist_notified: boolean; message: string }> => {
    const response = await api.post(`/admin/reservations/items/${itemId}/return`);
    return response.data;
  },
  getWaitlist: async (itemId: number, startDate?: string): Promise<AdminWaitlist> => {
    const response = await api.get("/admin/reservations/waitlist", {
      params: { item_id: itemId, start_date: startDate },
    });
    return { ...response.data, entries: asArray(response.data?.entries) };
  },
  getAllWaitlists: async (): Promise<AdminQueuedEntry[]> => {
    const response = await api.get("/admin/reservations/waitlists");
    return asArray(response.data?.entries);
  },
  removeWaitlistEntry: async (id: number): Promise<{ message: string; next_notified: boolean }> => {
    const response = await api.delete(`/admin/reservations/waitlist/${id}`);
    return response.data;
  },
  advanceWaitlist: async (
    itemId: number,
    startDate?: string,
  ): Promise<{ message: string; next_notified: boolean }> => {
    const response = await api.post("/admin/reservations/waitlist/advance", {
      item_id: itemId,
      start_date: startDate,
    });
    return response.data;
  },
};

export const photoReportsApi = {
  list: async (filter: PhotoReportsFilter): Promise<PhotoReportsPage> => {
    const response = await api.get("/admin/photos/reports", {
      params: {
        status: filter.status || undefined,
        reason: filter.reason || undefined,
        delivery: filter.delivery || undefined,
        limit: filter.limit,
        offset: filter.offset,
      },
    });
    return response.data;
  },
  get: async (id: number): Promise<PhotoReport> => {
    const response = await api.get(`/admin/photos/reports/${id}`);
    return response.data;
  },
  decide: async (
    id: number,
    decision: "approve" | "reject",
    note: string,
  ): Promise<PhotoReport> => {
    const response = await api.post(`/admin/photos/reports/${id}/decision`, { decision, note });
    return response.data;
  },
  retry: async (id: number): Promise<{ retried: number }> => {
    const response = await api.post(`/admin/photos/reports/${id}/retry`);
    return response.data;
  },
  /** One batch of "approve all": call again with the failed ids in skip while remaining > 0. */
  approveAll: async (reason: PhotoReportReason | "", skip: number[]): Promise<ApproveAllResult> => {
    const response = await api.post<ApproveAllResult>("/admin/photos/reports/approve-all", {
      reason,
      skip,
    });
    return response.data;
  },
  // A null clubId removes the link: reports of that album then go to administrators only.
  setAlbumClub: async (albumId: number, clubId: number | null) => {
    await api.put(`/admin/photos/albums/${albumId}/club`, { club_id: clubId });
  },
};

/** Fetches an image that needs the panel's token (an <img> cannot send it): returns an object URL to revoke. */
export const fetchAuthorizedImage = async (path: string, signal?: AbortSignal): Promise<string> => {
  const url = new URL(path.replace(/^\/+/, ""), `${API_BASE_URL.replace(/\/+$/, "")}/`);
  const token = typeof window !== "undefined" ? localStorage.getItem("adminToken") : null;
  const response = await fetch(url, {
    headers: token ? { Authorization: `Bearer ${token}` } : {},
    signal,
  });
  if (!response.ok) throw new Error(`Image request failed with status ${response.status}`);
  return URL.createObjectURL(await response.blob());
};

/** Review of the photobooth's pictures before they reach the app. */
export const photoboothReviewApi = {
  pending: async (): Promise<PhotoboothPendingFolder[]> => {
    const response = await api.get<PhotoboothPendingFolder[]>("/admin/photobooth/pending");
    return response.data ?? [];
  },
  pictures: async (folderId: string): Promise<PhotoboothPendingPicture[]> => {
    const response = await api.get<PhotoboothPendingPicture[]>(
      `/admin/photobooth/pending/${encodeURIComponent(folderId)}/pictures`,
    );
    return response.data ?? [];
  },
  approve: async (folderId: string): Promise<PhotoboothApproveResult> => {
    const response = await api.post<PhotoboothApproveResult>(
      `/admin/photobooth/pending/${encodeURIComponent(folderId)}/approve`,
    );
    return response.data;
  },
  deletePicture: async (id: number) => {
    await api.delete(`/admin/photobooth/pictures/${id}`);
  },
  picturePath: (id: number, size: "thumb" | "preview") =>
    `/admin/photobooth/pictures/${id}?size=${size}`,
  /** Per gallery album, the booth's pictures awaiting approval and approved. */
  albumCounts: async (): Promise<PhotoboothAlbumCount[]> => {
    const response = await api.get<PhotoboothAlbumCount[]>("/admin/photobooth/albums");
    return response.data ?? [];
  },
  albumPictures: async (albumId: number): Promise<PhotoboothAlbumFolder[]> => {
    const response = await api.get<PhotoboothAlbumFolder[]>(
      `/admin/photobooth/albums/${albumId}/pictures`,
    );
    return response.data ?? [];
  },
};

/** Events prepared for the photobooth: the booths download their settings, layouts and frames. */
export const photoboothEventsApi = {
  stats: async (): Promise<PhotoboothStats> => {
    const response = await api.get<PhotoboothStats>("/admin/photobooth/stats");
    return response.data;
  },
  catalog: async (): Promise<PhotoboothLayoutCatalog> => {
    const response = await api.get<PhotoboothLayoutCatalog>("/admin/photobooth/layouts");
    return response.data;
  },
  list: async (): Promise<PhotoboothEvent[]> => {
    const response = await api.get<PhotoboothEvent[]>("/admin/photobooth/events");
    return response.data ?? [];
  },
  create: async (settings: PhotoboothEventSettings): Promise<PhotoboothEvent> => {
    const response = await api.post<PhotoboothEvent>("/admin/photobooth/events", settings);
    return response.data;
  },
  update: async (id: number, settings: PhotoboothEventSettings): Promise<PhotoboothEvent> => {
    const response = await api.put<PhotoboothEvent>(`/admin/photobooth/events/${id}`, settings);
    return response.data;
  },
  remove: async (id: number) => {
    await api.delete(`/admin/photobooth/events/${id}`);
  },
  /** Sends the frame (PNG) of one layout. */
  uploadFrame: async (id: number, type: string, file: File): Promise<PhotoboothEventFrame> => {
    const form = new FormData();
    form.append("file", file, "frame.png");
    const token = localStorage.getItem("adminToken");
    const url = new URL(
      `admin/photobooth/events/${id}/frames/${encodeURIComponent(type)}`,
      `${API_BASE_URL.replace(/\/+$/, "")}/`,
    );
    const response = await fetch(url, {
      method: "PUT",
      headers: token ? { Authorization: `Bearer ${token}` } : {},
      body: form,
    });
    const data = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(data?.error ?? "L'envoi du fond a échoué");
    return data as PhotoboothEventFrame;
  },
  removeFrame: async (id: number, type: string) => {
    await api.delete(`/admin/photobooth/events/${id}/frames/${encodeURIComponent(type)}`);
  },
  /** For fetchAuthorizedImage; the hash only defeats the browser cache when the frame changes. */
  framePath: (id: number, type: string, sha256: string) =>
    `/admin/photobooth/events/${id}/frames/${encodeURIComponent(type)}?v=${sha256.slice(0, 12)}`,
  /** For fetchAuthorizedImage: the thumbnail of a collage of a studio event. */
  designPreviewPath: (id: number, designId: number, revision: number) =>
    `/admin/photobooth/events/${id}/designs/${designId}/preview?v=${revision}`,
};

/** Albums created from the Photos Drive: list them, hide or show them in the app and on transat.dev. */
export const photoAlbumsApi = {
  list: async (filter: PhotoAlbumsFilter): Promise<PhotoAlbumsPage> => {
    const response = await api.get<PhotoAlbumsPage>("/admin/photos/albums", {
      params: { q: filter.q || undefined, status: filter.status || undefined, page: filter.page },
    });
    return response.data;
  },
  setHidden: async (id: number, hidden: boolean): Promise<PhotoAlbum> => {
    const response = await api.put<PhotoAlbum>(`/admin/photos/albums/${id}/hidden`, { hidden });
    return response.data;
  },
};
